package storefront

import (
	"slices"
	"tabcommerce.io/domain/storefront/data"
	"testing"
)

func TestComplementaryProductsReachThemeAndCacheTags(t *testing.T) {
	page := &data.PageData{Product: &data.Product{ID: "1", Variants: []data.Variant{}, Complementary: []data.Product{{ID: "2", Title: "Scarf", URL: "/fr/products/scarf"}}}}
	bindings, tags := Bindings(page, Route{Kind: "product"}, "product", "https://shop.test", "/fr/products/shoe")
	product := bindings["product"].(map[string]interface{})
	items, ok := product["complementary"].([]interface{})
	if !ok || len(items) != 1 {
		t.Fatalf("complementary selections missing: %v", product["complementary"])
	}
	item := items[0].(map[string]interface{})
	if item["id"] != "2" || item["url"] != "/fr/products/scarf" {
		t.Fatalf("lost product identity/locale: %v", item)
	}
	if !slices.Contains(tags, "product:2") {
		t.Fatalf("missing complementary cache invalidation: %v", tags)
	}
}
