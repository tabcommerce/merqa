package pages

import (
	"testing"

	"tabcommerce.io/domain/storefront/data"
)

func TestProductSEOOnlyOverridesSearchBindings(t *testing.T) {
	data := &data.PageData{Product: &data.Product{Title: "Product name", SEOTitle: "Search title", SEODescription: "Search summary"}}
	got, _ := bindings(data, Route{}, "product", "https://shop.example", "/product/example/")
	if got["page_title"] != "Search title" || got["page_description"] != "Search summary" {
		t.Fatalf("search bindings = %#v", got)
	}
	product := got["product"].(map[string]interface{})
	if product["title"] != "Product name" {
		t.Fatal("SEO changed product title")
	}
	data.Product.SEOTitle = ""
	got, _ = bindings(data, Route{}, "product", "https://shop.example", "/product/example/")
	if got["page_title"] != "Product name" {
		t.Fatal("older Bridge must retain product title fallback")
	}
}
