package inventory

import (
	"reflect"
	"testing"
)

func TestPickupSharesOneOwnersStockAcrossCartKeys(t *testing.T) {
	stock := map[int64]Stock{9: {Quantity: 10, Named: map[int64]int64{2: 5}}}
	lines := []RouteLine{{Key: "red", OwnerID: 9, Quantity: 3}, {Key: "blue", OwnerID: 9, Quantity: 3, Backorders: true}}
	if CanPickup(lines, stock, 2) {
		t.Fatal("pickup reused a sibling's stock or counted backorders/Unassigned")
	}
	lines[1].Quantity = 2
	if !CanPickup(lines, stock, 2) {
		t.Fatal("pickup refused exact shared-owner coverage")
	}
}

func TestRouteRanksWholeOrderBySharedOwner(t *testing.T) {
	lines := []RouteLine{{"red", 9, 2, false}, {"blue", 9, 2, false}}
	stock := map[int64]Stock{9: {Quantity: 10, Named: map[int64]int64{8: 2, 6: 4, 1: 4}}}
	got, ok := Route(lines, stock, []int64{8, 6, 1}, 3)
	want := []Shipment{{6, []ShipmentLine{{"red", 9, 2, false}, {"blue", 9, 2, false}}}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (%t), want %+v", got, ok, want)
	}
}

func TestRouteSplitsByRemainingUnitsThenRank(t *testing.T) {
	lines := []RouteLine{{"red", 1, 1, false}, {"blue", 1, 2, false}, {"hat", 2, 3, false}, {"tie", 3, 2, false}}
	stock := map[int64]Stock{
		1: {Quantity: 6, Named: map[int64]int64{8: 3, 3: 2, 1: 1}},
		2: {Quantity: 3, Named: map[int64]int64{3: 3}},
		3: {Quantity: 3, Named: map[int64]int64{6: 2, 1: 1}},
	}
	// 3 covers five units first. Of what remains, 6 ties 1 at two
	// units. Finally 8 wins the last blue unit. Return shipments by rank.
	got, ok := Route(lines, stock, []int64{8, 6, 3, 1}, 4)
	want := []Shipment{
		{8, []ShipmentLine{{"blue", 1, 1, false}}},
		{6, []ShipmentLine{{"tie", 3, 2, false}}},
		{3, []ShipmentLine{{"red", 1, 1, false}, {"blue", 1, 1, false}, {"hat", 2, 3, false}}},
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (%t), want %+v", got, ok, want)
	}
}

func TestRouteCapsSplitStockAndSeparatesResiduals(t *testing.T) {
	lines := []RouteLine{{"shoe", 1, 4, true}, {"hat", 2, 2, false}}
	stock := map[int64]Stock{
		1: {Quantity: 4, Reserved: 1, Named: map[int64]int64{8: 2, 6: 2}},
		2: {Quantity: 2},
	}
	got, ok := Route(lines, stock, []int64{8, 6}, 2)
	want := []Shipment{
		{8, []ShipmentLine{{"shoe", 1, 2, false}, {"shoe", 1, 1, true}}},
		{6, []ShipmentLine{{"shoe", 1, 1, false}}},
		{0, []ShipmentLine{{"hat", 2, 2, false}}},
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (%t), want %+v", got, ok, want)
	}
	lines[0].Backorders = false
	if partial, ok := Route(lines, stock, []int64{8, 6}, 2); ok || partial != nil {
		t.Fatalf("routed unbacked non-backorder units: %+v", partial)
	}
}

func TestRouteUnverifiedOnlyUsesNativeBackedUnassigned(t *testing.T) {
	lines := []RouteLine{{"red", 9, 2, true}, {"blue", 9, 1, true}}
	for _, owner := range []Stock{
		{Quantity: 5, Reserved: 2, Named: map[int64]int64{8: 4}, Unverified: true},
		{Quantity: 5, Reserved: 2, Named: map[int64]int64{8: 7}},
	} {
		stock := map[int64]Stock{9: owner}
		got, ok := Route(lines, stock, []int64{8}, 2)
		want := []Shipment{{0, []ShipmentLine{{"red", 9, 2, false}, {"blue", 9, 1, false}}}}
		if !ok || !reflect.DeepEqual(got, want) || CanPickup(lines, stock, 8) {
			t.Fatalf("unverified: got %+v (%t), want only %+v and no pickup", got, ok, want)
		}
		short := []RouteLine{lines[0], {"blue", 9, 2, true}}
		if got, ok := Route(short, stock, []int64{8}, 2); ok || got != nil {
			t.Fatalf("unverified stock routed above native availability: %+v", got)
		}
	}
}

func TestBackorderStartsAfterAvailableUnassigned(t *testing.T) {
	stock := map[int64]Stock{9: {Quantity: 5, Reserved: 1, Named: map[int64]int64{2: 2}}}
	got, ok := Route([]RouteLine{{"red", 9, 6, true}}, stock, []int64{2, 3}, 2)
	want := []Shipment{{2, []ShipmentLine{{"red", 9, 2, false}, {"red", 9, 2, true}}}, {0, []ShipmentLine{{"red", 9, 2, false}}}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v; want %+v", got, want)
	}
}

func TestRouteDoesNotRelabelIneligibleOrPendingStockAsUnassigned(t *testing.T) {
	stock := map[int64]Stock{9: {
		Quantity: 10, Reserved: 1, Named: map[int64]int64{8: 4, 1: 2},
		Pending: map[int64]int64{8: 1}, Held: map[int64]int64{0: 1},
	}}
	lines := []RouteLine{{"red", 9, 5, false}, {"blue", 9, 2, false}}
	// 3 at location 8, plus 3 free Unassigned shared across both keys.
	if got, ok := Route(lines, stock, []int64{8}, 2); ok || got != nil {
		t.Fatalf("borrowed restricted, held or pending units: %+v", got)
	}
	lines[1].Quantity = 1
	got, ok := Route(lines, stock, []int64{8}, 2)
	want := []Shipment{{8, []ShipmentLine{{"red", 9, 3, false}}}, {0, []ShipmentLine{{"red", 9, 2, false}, {"blue", 9, 1, false}}}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (%t), want %+v", got, ok, want)
	}
}

func TestRouteOneActiveLocationYieldsOneShipment(t *testing.T) {
	stock := map[int64]Stock{
		1: {Quantity: 2, Named: map[int64]int64{8: 1}},
		2: {Quantity: 1, Named: map[int64]int64{8: 1}},
	}
	lines := []RouteLine{{"red", 1, 2, false}, {"hat", 2, 3, true}}
	got, ok := Route(lines, stock, []int64{8}, 1)
	want := []Shipment{{0, []ShipmentLine{{"red", 1, 2, false}, {"hat", 2, 1, false}, {"hat", 2, 2, true}}}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v (%t), want %+v", got, ok, want)
	}
}
