package stores

import (
	"encoding/json"
	"strings"
	"testing"

	module "tabcommerce.io/api/internal/modules/stores"
)

// The Admin reads the store's day from the shop: date presets and expiry
// follow the store's timezone, not the browser's.
func TestShopCarriesStoreTimezone(t *testing.T) {
	raw, err := json.Marshal(shopDTO(module.Shop{Name: "Shop", Currency: "EUR", PriceDecimals: 2, Timezone: "Europe/Paris"}))
	if err != nil || !strings.Contains(string(raw), `"timezone":"Europe/Paris"`) {
		t.Fatalf("shop %s %v", raw, err)
	}
	// The fields the Admin reads are always there: the inventory switch, and admin_url, empty.
	raw, _ = json.Marshal(shopDTO(module.Shop{Name: "Shop", Inventory: module.InventoryPolicy{ReadOnly: true}}))
	if !strings.Contains(string(raw), `"timezone":""`) || !strings.Contains(string(raw), `"admin_url":""`) || !strings.Contains(string(raw), `"inventory":{"read_only":true}`) {
		t.Fatalf("shop %s", raw)
	}
}
