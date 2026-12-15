package storefront

import (
	"testing"

	"tabcommerce.io/domain/storefront/data"
)

// Product summaries in lists carry no variants, but Shopify themes read the
// card's availability and price from selected_or_first_available_variant
// (Impact's sold-out badge). The summary answers it from the product itself.
func TestProductSummaryAnswersFirstAvailableVariant(t *testing.T) {
	compare := int64(3900)
	sold := ProductDrop(data.Product{ID: "7", Title: "Tee", PriceMin: 2900, PriceMax: 2900, CompareAtMin: &compare, InStock: false}, "")
	v, ok := sold["selected_or_first_available_variant"].(map[string]interface{})
	if !ok || v["available"] != false || v["price"] != int64(2900) || v["compare_at_price"] != int64(3900) {
		t.Fatalf("sold-out summary variant %#v", sold["selected_or_first_available_variant"])
	}
	if sold["variants"] != nil {
		t.Fatalf("a summary must not invent a purchasable variant list: %#v", sold["variants"])
	}
	in := ProductDrop(data.Product{ID: "8", PriceMin: 100, PriceMax: 100, InStock: true}, "")
	if v := in["selected_or_first_available_variant"].(map[string]interface{}); v["available"] != true {
		t.Fatalf("in-stock summary %#v", v)
	}
}
