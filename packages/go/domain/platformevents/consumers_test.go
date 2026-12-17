package platformevents

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func wanted(t *testing.T, e Event) bool {
	t.Helper()
	ok, err := Wanted(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestRegistry(t *testing.T) {
	for _, tc := range []struct {
		event Event
		want  bool
	}{
		{Event{Type: "email.requested", Origin: OriginPlatform, Changes: map[string]string{"template": "customer_invoice"}}, true},
		{Event{Type: "email.requested", Origin: OriginPlatform, Changes: map[string]string{"template": "invented"}}, false},
		{Event{Type: "order.status_changed", Origin: OriginPlatform}, false},
		{Event{Type: "product.changed", Origin: OriginWoo}, false},
		{Event{Type: "shop.settings_changed", Origin: OriginWoo, Changes: map[string]string{"field": "woocommerce_currency"}}, true},
		{Event{Type: "shop.settings_changed", Origin: OriginPlatform, Changes: map[string]string{"field": "WPLANG"}}, true},
		{Event{Type: "shop.settings_changed", Origin: OriginWoo, Changes: map[string]string{"field": "woocommerce_default_country"}}, true},
		{Event{Type: "shop.settings_changed", Origin: OriginWoo, Changes: map[string]string{"field": "blogname"}}, false},
		{Event{Type: "product.changed", Origin: OriginWoo, Changes: map[string]string{"field": "woocommerce_currency"}}, false},
	} {
		if got := wanted(t, tc.event); got != tc.want {
			t.Errorf("Wanted(%+v) = %v", tc.event, got)
		}
	}
	if names := Names(); len(names) != 2 || names[0] != "notifications" || names[1] != "market_directory" {
		t.Fatalf("Names = %v", names)
	}
}

// The apps consumer keeps store topics started on the platform (and the platform's own topics) for which
// its edition's store check finds a subscriber; the check runs only for events the rule accepts, and its
// failure is not an answer (application-events.md "Which events are delivered").
func TestAppsConsumer(t *testing.T) {
	saved := Consumers
	t.Cleanup(func() { Consumers = saved })
	store := uuid.New()
	asked := 0
	var answer error
	Register(Apps.With(func(_ context.Context, e Event) (bool, error) {
		asked++
		return e.StoreID == store && e.ResourceID != "nobody", answer
	}))
	for _, c := range []struct {
		event Event
		want  bool
		asks  int
	}{
		{Event{StoreID: store, Type: "product.changed", Origin: OriginPlatform, Kind: "product", ResourceID: "1"}, true, 1},
		{Event{StoreID: store, Type: "product.changed", Origin: OriginPlatform, Kind: "product", ResourceID: "nobody"}, false, 1},
		{Event{StoreID: uuid.New(), Type: "product.changed", Origin: OriginPlatform, Kind: "product", ResourceID: "1"}, false, 1},
		{Event{StoreID: store, Type: "product.changed", Origin: OriginWoo, Kind: "product", ResourceID: "1"}, false, 0},
		{Event{StoreID: store, Type: "catalog.sync_required", Origin: OriginWoo, Kind: "catalog", ResourceID: "0"}, true, 1},
		{Event{StoreID: store, Type: "order.status_changed", Origin: OriginPlatform, Kind: "order", ResourceID: "1"}, false, 0},
	} {
		asked = 0
		if got := wanted(t, c.event); got != c.want || asked != c.asks {
			t.Errorf("%+v: wanted %v after %d store checks", c.event, got, asked)
		}
	}
	answer = errors.New("database unavailable")
	if _, err := Wanted(context.Background(), Event{StoreID: store, Type: "order.cancelled", Origin: OriginPlatform, Kind: "order", ResourceID: "1"}); err == nil {
		t.Fatal("a failed store check was taken for an answer")
	}
	if names := Names(); names[len(names)-1] != "apps" {
		t.Fatalf("Names = %v", names)
	}
}

func TestPurchaseTopicsAreNativeAndSeparateFromMailingLists(t *testing.T) {
	for _, kind := range []string{"activated", "renewed", "attention", "skipped", "paused", "cancelled"} {
		e := Event{Origin: OriginPlatform, Type: "purchase_contract." + kind, Kind: "purchase_contract"}
		if !Apps.Wants(e) || Klaviyo.Wants(e) || Notifications.Wants(e) {
			t.Fatalf("unexpected consumers for %s", e.Type)
		}
		e.Kind = "subscription"
		if Apps.Wants(e) {
			t.Fatalf("accepted mailing list event as %s", e.Type)
		}
		e.Kind = "purchase_contract"
		e.Origin = OriginWoo
		if Apps.Wants(e) {
			t.Fatalf("accepted imported event as %s", e.Type)
		}
	}
}
