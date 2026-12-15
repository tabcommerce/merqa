package storefront

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	themerefs "tabcommerce.io/themeproto/refs"
	themevalues "tabcommerce.io/themeproto/values"
)

func ref(kind, id string) map[string]interface{} {
	return map[string]interface{}{"kind": kind, "id": id}
}

// fieldGraph is what a reader builds for a Tee whose fields point at Socks, a Socks variant and a
// page the shopper may not see (it has no node).
func fieldGraph() *themerefs.DataGraph {
	socks := map[string]interface{}{"id": "21", "title": "Socks", "url": "/products/socks", "price": int64(500)}
	return &themerefs.DataGraph{Version: 1, CachePolicy: "no-store", Roots: map[string]*string{}, Nodes: map[string]themerefs.DataNode{
		"product:10": {Kind: "product", ID: "10", System: map[string]interface{}{"id": "10"}, Fields: map[string]themerefs.DataField{
			"custom.weight_g":   {Type: "number_integer", Value: int64(180)},
			"custom.pairs_with": {Type: "product_reference", IsList: true, Value: []interface{}{ref("product", "21"), ref("product", "99")}},
			"custom.best_size":  {Type: "variant_reference", Value: ref("variant", "31")},
			"custom.care":       {Type: "page_reference", Value: ref("page", "7")},
		}},
		"variant:11": {Kind: "variant", ID: "11", Fields: map[string]themerefs.DataField{"custom.fit": {Type: "single_line_text_field", Value: "slim"}}},
		"product:21": {Kind: "product", ID: "21", System: map[string]interface{}{"id": "21", "resource": socks}, Fields: map[string]themerefs.DataField{
			"custom.material": {Type: "single_line_text_field", Value: "wool"}}},
		"variant:31": {Kind: "variant", ID: "31", System: map[string]interface{}{"id": "31", "resource": map[string]interface{}{
			"id": "31", "title": "M", "url": "/products/socks?variant=31", "product": socks}}},
	}}
}

// Product and variant drops carry the fields ApplyCustomData projects from the page's graph, typed
// for Liquid, with references as their visible targets.
func TestProductDropCarriesStorefrontFields(t *testing.T) {
	page := &data.PageData{CustomData: fieldGraph(), Product: &data.Product{ID: "10", Title: "Tee", Variants: []data.Variant{{ID: "11"}, {ID: "12"}}},
		Resources: struct {
			Products    []data.Product    `json:"products"`
			Collections []data.Collection `json:"collections"`
			Pages       []data.Page       `json:"pages"`
			Menus       []data.Menu       `json:"menus"`
			Images      []data.Image      `json:"images"`
			Blogs       []data.Blog       `json:"blogs"`
		}{Products: []data.Product{{ID: "21", Title: "Socks"}}}}
	if err := ApplyCustomData(page, nil); err != nil {
		t.Fatal(err)
	}
	drop := ProductDrop(*page.Product, "")
	custom := drop["metafields"].(map[string]interface{})["custom"].(map[string]interface{})
	if w := custom["weight_g"].(themevalues.Metafield); w["value"] != int64(180) || w["type"] != "number_integer" || w["is_list"] != false {
		t.Fatalf("integer field %#v", w)
	}
	pairs := custom["pairs_with"].(themevalues.Metafield)["value"].([]interface{})
	if len(pairs) != 1 || pairs[0].(map[string]interface{})["title"] != "Socks" || pairs[0].(map[string]interface{})["url"] != "/products/socks" {
		t.Fatalf("a product list holds its visible targets: %#v", pairs)
	}
	if pairs[0].(map[string]interface{})["metafields"] != nil {
		t.Fatalf("an open field's target carries no fields of its own (one hop): %#v", pairs[0])
	}
	best := custom["best_size"].(themevalues.Metafield)["value"].(map[string]interface{})
	if best["title"] != "M" || best["url"] != "/products/socks?variant=31" || best["product"].(map[string]interface{})["title"] != "Socks" {
		t.Fatalf("a variant target links to its product with the variant selected: %#v", best)
	}
	// An untyped nil, so Liquid treats a hidden target as blank.
	if v := custom["care"].(themevalues.Metafield)["value"]; v != nil {
		t.Fatalf("a hidden target must be nil, got %#v", v)
	}
	variants := drop["variants"].([]interface{})
	if fit := variants[0].(map[string]interface{})["metafields"].(map[string]interface{})["custom"].(map[string]interface{})["fit"].(themevalues.Metafield); fit["value"] != "slim" {
		t.Fatalf("variant field %#v", fit)
	}
	if _, has := variants[1].(map[string]interface{})["metafields"]; has {
		t.Fatal("a variant without fields has no metafields")
	}
	if socks := ProductDrop(page.Resources.Products[0], ""); socks["metafields"].(map[string]interface{})["custom"].(map[string]interface{})["material"] == nil {
		t.Fatal("every product on the page gets its own fields")
	}

	// The graph travels as JSON to CLI preview and projects to the same values there.
	raw, _ := json.Marshal(page)
	var remote data.PageData
	if err := json.Unmarshal(raw, &remote); err != nil {
		t.Fatal(err)
	}
	if err := ApplyCustomData(&remote, nil); err != nil {
		t.Fatal(err)
	}
	local, _ := json.Marshal(page.Product.Metafields)
	travelled, _ := json.Marshal(remote.Product.Metafields)
	if string(local) != string(travelled) {
		t.Fatalf("projection differs after JSON:\n%s\n%s", local, travelled)
	}
	if w := remote.Product.Metafields["custom"].(map[string]interface{})["weight_g"].(themevalues.Metafield)["value"]; w != int64(180) {
		t.Fatalf("an integer decoded from JSON stays an integer: %#v", w)
	}
}

// Fields a template selects for listed products (custom_data, root product:listed) join the
// product's own storefront fields; a selected field wins, as it may carry deeper hops.
func TestListedSelectionsMergeWithStorefrontFields(t *testing.T) {
	own := data.Metafields{"custom": map[string]interface{}{"material": themevalues.Metafield{"value": "wool"}, "fit": themevalues.Metafield{"value": "slim"}}}
	page := &data.PageData{Collection: &data.Collection{ID: "3", Products: []data.Product{{ID: "6", Metafields: own}}}}
	page.Route.Kind, page.Route.Found = "collection", true
	selected := map[string]interface{}{
		"custom":  map[string]interface{}{"material": themevalues.Metafield{"value": "selected"}, "origin": themevalues.Metafield{"value": "PT"}},
		"reviews": map[string]interface{}{"rating": themevalues.Metafield{"type": "rating"}},
	}
	page.CustomBindings = themevalues.Bindings{themerefs.ResourcesBinding: map[string]interface{}{"product:6": map[string]interface{}{"metafields": selected}}}
	out, _ := Bindings(page, Route{Kind: "collection"}, "collection", "https://shop.test", "/collections/x")
	card := out["collection"].(map[string]interface{})["products"].([]interface{})[0].(map[string]interface{})
	fields := card["metafields"].(map[string]interface{})
	custom := fields["custom"].(map[string]interface{})
	if custom["material"].(themevalues.Metafield)["value"] != "selected" || custom["fit"].(themevalues.Metafield)["value"] != "slim" || custom["origin"].(themevalues.Metafield)["value"] != "PT" || fields["reviews"] == nil {
		t.Fatalf("merged card fields %#v", fields)
	}
	if own["custom"].(map[string]interface{})["origin"] != nil {
		t.Fatal("merging changed the product's own fields")
	}
}
