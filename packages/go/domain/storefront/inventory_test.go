package storefront

import (
	"testing"

	bridge "tabcommerce.io/domain/storefront/data"
)

// variant.inventory_quantity is the count the store shows (storefront-shopping.md
// "Public stock"), nil when Woo's stock display hides it; list summaries have none.
func TestPublicInventoryQuantity(t *testing.T) {
	three := 3
	p := bridge.Product{ID: "1", Title: "Hat", InStock: true, Variants: []bridge.Variant{
		{ID: "11", Title: "Small", InStock: true, PublicStock: &three},
		{ID: "12", Title: "Large", InStock: true},
	}}
	drop := ProductDrop(p, "")
	variants := drop["variants"].([]interface{})
	if got := variants[0].(map[string]interface{})["inventory_quantity"]; got != 3 {
		t.Fatalf("public count = %#v", got)
	}
	if got, ok := variants[1].(map[string]interface{})["inventory_quantity"]; !ok || got != nil {
		t.Fatalf("hidden count = %#v (present %v), want untyped nil", got, ok)
	}
	if got := drop["selected_or_first_available_variant"].(map[string]interface{})["inventory_quantity"]; got != 3 {
		t.Fatalf("selected variant count = %#v", got)
	}
	summary := ProductDrop(bridge.Product{ID: "1", Title: "Hat", InStock: true}, "")
	if _, ok := summary["selected_or_first_available_variant"].(map[string]interface{})["inventory_quantity"]; ok {
		t.Fatal("list summary carries a stock count")
	}
}
