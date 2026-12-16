package sample

import (
	"strings"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"testing"
)

func TestCatalogURLs(t *testing.T) {
	sel := storefront.Selection{Prefix: "/fr", Market: Directory().Markets[0]}
	product := Product(sel.Prefix)
	if product.URL != "/fr/products/sample-shirt" {
		t.Fatalf("product URL: %s", product.URL)
	}
	shop := Page(data.PageDataRequest{Route: data.Route{Kind: "shop", Page: 1}}, sel)
	if shop.Collection.URL != "/fr/collections/all" {
		t.Fatalf("shop URL: %s", shop.Collection.URL)
	}
	collection := Page(data.PageDataRequest{Route: data.Route{Kind: "collection", Path: "sample", Page: 1}}, sel)
	if len(product.Collections) != 1 || product.Collections[0].URL != collection.Collection.URL || product.Collections[0].Title != collection.Collection.Title {
		t.Fatalf("the sample product names its collection: %+v", product.Collections)
	}
}

// Sample data answers the platform pickers too: its images (the logo among
// them) and its main menu resolve like the sample products do, and every
// image has a file the CLI can serve.
func TestSampleResolvesImagesAndMenus(t *testing.T) {
	sel := storefront.Selection{Prefix: "/fr", Market: Directory().Markets[0]}
	page := Page(data.PageDataRequest{Route: data.Route{Kind: "index"}, Refs: []data.Ref{{Kind: "image", ID: LogoID}, {Kind: "menu", ID: MenuID}, {Kind: "image", ID: "42"}}}, sel)
	if len(page.Resources.Images) != 1 || page.Resources.Images[0].ID != LogoID || page.Resources.Images[0].Src == "" {
		t.Fatalf("images: %+v", page.Resources.Images)
	}
	if len(page.Resources.Menus) != 1 || page.Resources.Menus[0].ID != MenuID || len(page.Resources.Menus[0].Items) == 0 || !strings.HasPrefix(page.Resources.Menus[0].Items[0].URL, "/fr/") {
		t.Fatalf("menus: %+v", page.Resources.Menus)
	}
	for _, image := range Images() {
		name, ok := strings.CutPrefix(image.Src, AssetPath)
		if !ok {
			t.Fatalf("%s is not served from %s", image.Src, AssetPath)
		}
		if b, err := Asset(name); err != nil || len(b) == 0 {
			t.Fatalf("%s: no file (%v)", image.Src, err)
		}
	}
	if _, err := Asset("../sample.go"); err == nil {
		t.Fatal("assets escape their directory")
	}
}

func TestPredictiveSearch(t *testing.T) {
	for term, want := range map[string]int{"SHI": 1, "sample sh": 1, "sample-0": 1, "hirt": 0, "001": 0, "cotton": 0} {
		got := Query(data.ProductQuery{Search: term, Prefix: true}, storefront.Selection{})
		if got.Total != want {
			t.Errorf("suggestions for %q: got %d, want %d", term, got.Total, want)
		}
	}
}
