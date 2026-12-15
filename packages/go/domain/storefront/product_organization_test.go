package storefront

import (
	bridge "tabcommerce.io/domain/storefront/data"
	"testing"
)

func TestProductOrganizationDrop(t *testing.T) {
	p := bridge.Product{Type: "variable", ProductType: "Shirts", Vendor: "Northwind"}
	out := ProductDrop(p, "")
	if out["type"] != "Shirts" || out["vendor"] != "Northwind" {
		t.Fatalf("organization: %#v", out)
	}
}

// A product is grouped by its collections only; the full product drop lists
// them in the stored order so a theme can build a breadcrumb from the store's
// menu. Like related products, a list summary leaves them out.
func TestProductDropListsItsCollections(t *testing.T) {
	p := bridge.Product{Variants: []bridge.Variant{}, Collections: []bridge.CollectionRef{
		{ID: "7", Handle: "lamps", Title: "Lamps", URL: "/collections/lamps"},
		{ID: "9", Handle: "desk-lamps", Title: "Desk lamps", URL: "/collections/desk-lamps"},
	}}
	out := ProductDrop(p, "")
	collections, _ := out["collections"].([]interface{})
	if len(collections) != 2 {
		t.Fatalf("collections: %#v", out["collections"])
	}
	first, _ := collections[0].(map[string]interface{})
	if first["id"] != "7" || first["handle"] != "lamps" || first["title"] != "Lamps" || first["url"] != "/collections/lamps" {
		t.Fatalf("first collection: %#v", first)
	}
	if _, has := out["categories"]; has {
		t.Fatal("the product drop still carries categories")
	}
	if none, ok := ProductDrop(bridge.Product{Variants: []bridge.Variant{}}, "")["collections"].([]interface{}); !ok || len(none) != 0 {
		t.Fatal("a product in no collection lists an empty array")
	}
}
