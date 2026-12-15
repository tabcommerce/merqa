package storefront

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/domain/storefront/data"
)

// The Bridge sends effective search values (storefront-seo.md); the head uses
// them unchanged, and a Bridge that predates them keeps the title fallback.
func TestContentSearchListingBindings(t *testing.T) {
	for _, tc := range []struct {
		name, template, payload, title, description string
	}{
		{"page", "page", `{"page":{"title":"About","seo_title":"About Kiln","seo_description":"Hand-thrown since 1998"}}`, "About Kiln", "Hand-thrown since 1998"},
		{"page from an older Bridge", "page", `{"page":{"title":"About"}}`, "About", ""},
		{"blog", "blog", `{"blog":{"title":"Journal","seo_title":"Kiln journal","seo_description":"Notes"}}`, "Kiln journal", "Notes"},
		{"blog from an older Bridge", "blog", `{"blog":{"title":"Journal"}}`, "Journal", ""},
		{"article", "article", `{"article":{"title":"Glazes","excerpt":"Ash glazes","seo_title":"On glazes","seo_description":"Why ash"}}`, "On glazes", "Why ash"},
		{"article with its blog", "article", `{"article":{"title":"Glazes","excerpt":"Ash glazes"},"blog":{"title":"Journal"}}`, "Glazes", "Ash glazes"},
		{"article from an older Bridge", "article", `{"article":{"title":"Glazes","excerpt":"Ash glazes"}}`, "Glazes", "Ash glazes"},
		{"collection", "collection", `{"collection":{"title":"Mugs","seo_title":"Stoneware mugs","seo_description":"Mugs for every day"}}`, "Stoneware mugs", "Mugs for every day"},
		{"collection from an older Bridge", "collection", `{"collection":{"title":"Mugs"}}`, "Mugs", ""},
	} {
		var page data.PageData
		if err := json.Unmarshal([]byte(tc.payload), &page); err != nil {
			t.Fatal(err)
		}
		got, _ := Bindings(&page, Route{Kind: tc.template}, tc.template, "https://shop.test", "/x/")
		if got["page_title"] != tc.title || stringOf(got["page_description"]) != tc.description {
			t.Errorf("%s: title %q description %q", tc.name, got["page_title"], got["page_description"])
		}
	}
	var search data.PageData
	_ = json.Unmarshal([]byte(`{"collection":{"title":"All","seo_title":"All products","seo_description":"Everything"}}`), &search)
	got, _ := Bindings(&search, Route{Kind: "search"}, "search", "https://shop.test", "/search")
	if got["page_title"] != "Search" || stringOf(got["page_description"]) != "" {
		t.Fatalf("search inherited the collection listing: %q %q", got["page_title"], got["page_description"])
	}
}

func stringOf(v interface{}) string {
	s, _ := v.(string)
	return s
}
