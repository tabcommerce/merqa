package orders

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// A backorder can be the only planned row at its warehouse. Its receipt
// still has a known location but no stock to credit.
func TestAssignedBackorderWithoutLocalDeduction(t *testing.T) {
	s := newShop(t)
	s.exec("UPDATE commerce.products SET backorders='yes' WHERE id=$1", s.shirt)
	s.exec("UPDATE commerce.stock_balances SET quantity=0 WHERE owner_id=$1", s.shirt)
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
	s.stock(s.shirt, 13, 1)
	id, line := s.shippedOrder()
	s.paid(id)
	loc := int64(12)
	in := ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}}
	ctx := t.Context()
	first, err := s.svc.CreateShipment(ctx, s.actor, id, in)
	if err != nil {
		t.Fatal(err)
	}
	receive := func(shipment int64, credit int) {
		t.Helper()
		yes := true
		lines := []OperationLine{{ID: line, ShipmentID: shipment, Quantity: 1, Restock: &yes}}
		run := func(action, rid string) string {
			t.Helper()
			out, err := s.svc.Operate(ctx, s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Inspect", Lines: lines})
			if err != nil || out.Status != "saved" {
				t.Fatal(action, out, err)
			}
			return out.ReturnID
		}
		rid := run("return-authorize", "")
		run("return-receive", rid)
		if s.count("SELECT count(*) FROM commerce.order_return_lines WHERE return_id=$1 AND received_qty=1 AND restocked_qty=$2 AND other_qty=1-$2", uuid.MustParse(rid), credit) != 1 {
			t.Fatal("incorrect receipt disposition")
		}
	}
	receive(first.Shipments[0].ID, 0)
	if s.balance(s.shirt, 12) != 0 || s.count("SELECT deducted_qty FROM commerce.order_lines WHERE id=$1", line) != 1 {
		t.Fatal("backorder consumed stock")
	}
	in.LocationID = nil
	second, err := s.svc.CreateShipment(ctx, s.actor, id, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range second.Shipments {
		if sh.ID != first.Shipments[0].ID {
			if sh.LocationID == nil || *sh.LocationID != 13 {
				t.Fatal("remaining physical warehouse was not implied")
			}
			receive(sh.ID, 1)
		}
	}
	if s.balance(s.shirt, 13) != 1 || s.count("SELECT deducted_qty FROM commerce.order_lines WHERE id=$1", line) != 0 {
		t.Fatal("missing original warehouse credit")
	}
}

// Vary the route order, credits before shipment, shipments and cancellation
// amounts independently. The same line must balance at every intermediate step.
func TestShipmentCapacityConservation(t *testing.T) {
	type row = sqlc.AdminOrderPlanRow
	slots := []row{
		{LineID: 1, OwnerID: 7, LocationID: 12, Quantity: 2},
		{LineID: 1, OwnerID: 7, LocationID: 13, Quantity: 2},
		{LineID: 1, OwnerID: 7, LocationID: 12, Quantity: 2, Backorder: true},
	}
	shipment := func(loc int64, n int) sqlc.AdminOrderFulfillmentsRow {
		items, err := json.Marshal([]shippedItem{{LineID: 1, Quantity: n}})
		if err != nil {
			t.Fatal(err)
		}
		return sqlc.AdminOrderFulfillmentsRow{LocationID: pgtype.Int8{Int64: loc, Valid: true}, Items: items}
	}
	for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		for credited := 0; credited <= 2; credited++ {
			slots[0].RefundUnshipped = int32(credited)
			plan := []row{slots[order[0]], slots[order[1]], slots[order[2]]}
			for a := 0; a <= 4-credited; a++ {
				for b := 0; b <= 2; b++ {
					shipped := []sqlc.AdminOrderFulfillmentsRow{shipment(12, a), shipment(13, b)}
					free12, free13 := max(0, 2-credited-a), 2-b
					for pending := 0; pending <= 6-credited-a-b; pending++ {
						open := shipmentCapacity(plan, shipped, map[int64]int{1: pending})
						var got [3]int
						for pos, slot := range order {
							got[slot] = open[pos]
						}
						if got[0] < 0 || got[0] > free12 || got[1] < 0 || got[1] > free13 || got[0]+got[1] != min(pending, free12+free13) || got[2] != max(0, pending-free12-free13) {
							t.Fatalf("order=%v credited=%d shipped=(%d,%d) pending=%d got=%v", order, credited, a, b, pending, got)
						}
					}
				}
			}
		}
	}
}
