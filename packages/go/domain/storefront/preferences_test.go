package storefront

import (
	"encoding/json"
	"tabcommerce.io/domain/storefront/data"
	"testing"
)

func TestHomepagePreferencesRespectRouteAndFallback(t *testing.T) {
	var page data.PageData
	if err := json.Unmarshal([]byte(`{"shop":{"name":"Native name","description":"Native description","homepage_title":"Curated title","homepage_description":"Curated description"}}`), &page); err != nil {
		t.Fatal(err)
	}
	got, _ := Bindings(&page, Route{Kind: "index"}, "index", "https://shop.test", "/")
	if got["page_title"] != "Curated title" || got["page_description"] != "Curated description" {
		t.Fatalf("homepage projection: %+v", got)
	}
	page.Page = &data.Page{Title: "About"}
	got, _ = Bindings(&page, Route{Kind: "page"}, "page", "https://shop.test", "/about/")
	if got["page_title"] != "About" || got["page_description"] == "Curated description" {
		t.Fatal("homepage override leaked to another route")
	}
	page = data.PageData{Shop: data.Shop{Name: "Native name", Description: "Native description"}}
	got, _ = Bindings(&page, Route{Kind: "index"}, "index", "https://shop.test", "/")
	if got["page_description"] != "Native description" || got["page_title"] == "Curated title" {
		t.Fatal("native fallback lost")
	}
}
