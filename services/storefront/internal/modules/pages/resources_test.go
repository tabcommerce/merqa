package pages

import (
	"encoding/json"
	"slices"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	themerefs "tabcommerce.io/themeproto/refs"
)

// Collection and blog refs bind as collection and blog drops; there is no category drop.
func TestBindingsResolveCollectionAndBlogResources(t *testing.T) {
	page := &data.PageData{}
	page.Resources.Collections = []data.Collection{{ID: "5", Title: "Lamps", URL: "/collections/lamps", ProductCount: 12}}
	page.Resources.Blogs = []data.Blog{{ID: "9", Title: "Journal", URL: "/blogs/journal", Articles: []data.Article{{ID: "41", Title: "Hello"}}}}
	globals, tags := bindings(page, Route{Kind: "index"}, "index", "https://demo.test", "/")
	resources := globals[themerefs.ResourcesBinding].(map[string]interface{})
	collection, _ := resources["collection:5"].(map[string]interface{})
	blog, _ := resources["blog:9"].(map[string]interface{})
	if collection["title"] != "Lamps" || collection["url"] != "/collections/lamps" || collection["products_count"] != 12 {
		t.Fatalf("collection drop = %+v", collection)
	}
	if _, has := resources["category:5"]; has {
		t.Fatalf("a category drop was bound: %+v", resources)
	}
	if blog["title"] != "Journal" || len(blog["articles"].([]interface{})) != 1 {
		t.Fatalf("blog drop = %+v", blog)
	}
	joined := map[string]bool{}
	for _, tag := range tags {
		joined[tag] = true
	}
	if !joined["collection:5"] || joined["category:5"] || !joined["blog:9"] || !joined["article:41"] {
		t.Fatalf("tags = %v", tags)
	}
}

func TestDefaultLinklists(t *testing.T) {
	var page data.PageData
	if err := json.Unmarshal([]byte(`{"resources":{"menus":[{"id":"8","handle":"main-menu","title":"Main menu","items":[{"title":"Browse","url":"/collections/all"}]},{"id":"9","handle":"footer","title":"Footer"}]}}`), &page); err != nil {
		t.Fatal(err)
	}
	globals, tags := bindings(&page, Route{Kind: "index"}, "index", "https://demo.test", "/")
	menus, _ := globals["linklists"].(map[string]interface{})
	if menus["main-menu"] == nil || menus["footer"] == nil || !slices.Contains(tags, "menu:8") {
		t.Fatalf("linklists %v, tags %v", menus, tags)
	}
}
