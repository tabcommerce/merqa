package markets

import (
	"encoding/json"
	"strings"
	"testing"
)

// Markets no longer hold locations (inventory-operations.md "Order routing"):
// a stored row's legacy location_ids is not surfaced by a read, and a save
// never stores it again.
func TestLegacyMarketLocationsAreDropped(t *testing.T) {
	h := withMarkets(t)
	settings, err := h.svc.Get(h.ctx, h.store)
	if err != nil {
		t.Fatal(err)
	}
	read, _ := json.Marshal(settings)
	for _, gone := range []string{"location_ids", `"locations"`} {
		if strings.Contains(string(read), gone) {
			t.Errorf("market read surfaces %s: %s", gone, read)
		}
	}

	if _, err := h.save("1", us(), MarketInput{ID: "eu", Name: "European Union", Countries: []string{"FR", "DE"}}); err != nil {
		t.Fatal(err)
	}
	stored, _ := json.Marshal(h.document().rows)
	if strings.Contains(string(stored), "location_ids") || !strings.Contains(string(stored), "European Union") {
		t.Errorf("a save stores legacy location_ids again: %s", stored)
	}
}
