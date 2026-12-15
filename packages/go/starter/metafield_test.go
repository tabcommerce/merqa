package starter_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto/refs"
)

// productFieldTemplate is the starter's product template with Product field blocks after the
// price: one per field the test reads.
func productFieldTemplate(t *testing.T, fields ...[3]string) map[string][]byte {
	t.Helper()
	body, err := os.ReadFile("theme/templates/product.json")
	if err != nil {
		t.Fatal(err)
	}
	var tpl map[string]interface{}
	if err := json.Unmarshal(body, &tpl); err != nil {
		t.Fatal(err)
	}
	main := tpl["sections"].(map[string]interface{})["main"].(map[string]interface{})
	blocks := main["blocks"].(map[string]interface{})
	order := []interface{}{"title", "price"}
	for _, f := range fields {
		id := "field_" + f[2]
		blocks[id] = map[string]interface{}{"type": "_product-metafield", "settings": map[string]interface{}{"label": f[0], "namespace": f[1], "key": f[2]}}
		order = append(order, id)
	}
	main["block_order"] = order
	out, err := json.Marshal(tpl)
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{"templates/product.json": out}
}

// The Product field block renders a product's storefront custom fields from the page's Custom Data
// graph: typed scalars, text lists, references as links, and nothing for a missing value.
func TestStarterProductFieldBlockRendersCustomFields(t *testing.T) {
	ref := func(kind, id string) map[string]any { return map[string]any{"kind": kind, "id": id} }
	tee := data.Product{ID: "10", Title: "Tee", Slug: "tee", URL: "/products/tee/", PriceMin: 2700, PriceMax: 2700, InStock: true,
		Variants: []data.Variant{{ID: "10", Price: 2700, InStock: true}}}
	// The graph a reader builds for the page (domain/storefront/customgraph), projected as the
	// Storefront and CLI preview project it.
	page := &data.PageData{Product: &tee, CustomData: &refs.DataGraph{Version: 1, CachePolicy: "no-store", Roots: map[string]*string{}, Nodes: map[string]refs.DataNode{
		"product:10": {Kind: "product", ID: "10", Fields: map[string]refs.DataField{
			"custom.material":   {Type: "single_line_text_field", Value: "Organic <cotton>"},
			"custom.features":   {Type: "single_line_text_field", IsList: true, Value: []any{"Heavyweight", "Pre-shrunk"}},
			"custom.weight_g":   {Type: "number_integer", Value: int64(180)},
			"custom.release":    {Type: "date", Value: "2026-03-01"},
			"custom.pairs_with": {Type: "product_reference", IsList: true, Value: []any{ref("product", "21")}},
			"custom.care_page":  {Type: "page_reference", Value: ref("page", "5")},
			"custom.retired":    {Type: "page_reference", Value: ref("page", "6")},
		}},
		"product:21": {Kind: "product", ID: "21", System: map[string]any{"resource": map[string]any{"id": "21", "title": "Socks", "handle": "socks", "url": "/products/socks/"}}},
		"page:5":     {Kind: "page", ID: "5", System: map[string]any{"resource": map[string]any{"id": "5", "title": "Care guide", "handle": "care", "url": "/care/"}}},
	}}}
	if err := storefront.ApplyCustomData(page, nil); err != nil {
		t.Fatal(err)
	}
	b := bindings()
	b["product"] = storefront.ProductDrop(*page.Product, "")
	files := productFieldTemplate(t,
		[3]string{"Material", "custom", "material"}, [3]string{"Features", "custom", "features"}, [3]string{"Weight (g)", "custom", "weight_g"},
		[3]string{"Released", "custom", "release"}, [3]string{"Pairs with", "custom", "pairs_with"}, [3]string{"Care", "custom", "care_page"},
		[3]string{"Retired", "custom", "retired"}, [3]string{"Origin", "custom", "origin"})
	html := renderWith(t, files, "product", b)
	row := func(key string) string {
		return between(html, `data-product-field="custom.`+key+`"`, `</dl>`)
	}
	for key, want := range map[string]string{
		"material":   "<dd>Organic &lt;cotton&gt;</dd>",
		"features":   "<dd>Heavyweight, Pre-shrunk</dd>",
		"weight_g":   "<dd>180</dd>",
		"release":    `<time datetime="2026-03-01">`,
		"pairs_with": `<a class="link" href="/products/socks/">Socks</a>`,
		"care_page":  `<a class="link" href="/care/">Care guide</a>`,
	} {
		if got := row(key); !strings.Contains(got, want) {
			t.Errorf("%s row = %q, want it to contain %q", key, got, want)
		}
	}
	for _, key := range []string{"retired", "origin"} {
		if strings.Contains(html, `data-product-field="custom.`+key+`"`) {
			t.Errorf("a field without a value (%s) rendered a row", key)
		}
	}
}

// The default product template lists every field the merchant gave a place in the specifications,
// in the order the store sends them. Each value reads as its type, and text is escaped.
func TestStarterProductSpecificationsBlock(t *testing.T) {
	spec := func(key, name, typ string, list bool, value interface{}) map[string]interface{} {
		return map[string]interface{}{"key": "custom." + key, "name": name, "type": typ, "is_list": list, "value": value}
	}
	render := func(specs interface{}) string {
		b := bindings()
		tee := product("10", "Tee")
		if specs != nil {
			tee["specifications"] = specs
		}
		b["product"] = tee
		return renderWith(t, nil, "product", b)
	}
	html := render([]interface{}{
		spec("material", "Material & finish", "single_line_text_field", false, "Organic <cotton>"),
		spec("features", "Features", "single_line_text_field", true, []interface{}{"Heavyweight", "Pre-shrunk"}),
		spec("fabric", "Fabric", "single_line_text_field", true, []interface{}{"Wool", "Cotton, organic"}),
		spec("weight", "Weight (g)", "number_integer", false, int64(0)),
		spec("washable", "Washable", "boolean", false, true),
		spec("organic", "Organic", "boolean", false, false),
		spec("pairs", "Pairs with", "product_reference", true, []interface{}{map[string]interface{}{"id": "9"}, map[string]interface{}{"title": "Socks & co", "url": "/products/socks/"}}),
		spec("release", "Released", "date", false, "2026-03-01"),
		spec("care", "Care", "page_reference", false, map[string]interface{}{"title": "Care guide", "url": "/care/"}),
		spec("maker", "Maker", "metaobject_reference", false, map[string]interface{}{"id": "9", "handle": "maker"}),
		spec("empty", "Empty", "single_line_text_field", false, ""),
		spec("none", "None", "single_line_text_field", true, []interface{}{}),
		spec("gone", "Gone", "page_reference", false, nil),
	})
	list := between(html, `data-product-specifications`, `</dl>`)
	at := 0
	for _, want := range []string{
		"<dt>Material &amp; finish</dt><dd>Organic &lt;cotton&gt;</dd>", "<dt>Features</dt><dd>Heavyweight, Pre-shrunk</dd>", "<dt>Fabric</dt><dd>Wool; Cotton, organic</dd>", "<dt>Weight (g)</dt><dd>0</dd>",
		"<dt>Washable</dt><dd>Yes</dd>", "<dt>Organic</dt><dd>No</dd>", `<dt>Pairs with</dt><dd><a class="link" href="/products/socks/">Socks &amp; co</a></dd>`, `<dt>Released</dt><dd><time datetime="2026-03-01">`, `<dt>Care</dt><dd><a class="link" href="/care/">Care guide</a></dd>`,
	} {
		i := strings.Index(list[at:], want)
		if i < 0 {
			t.Fatalf("specifications = %s\nwant %q after the rows before it", list, want)
		}
		at += i + len(want)
	}
	if n := strings.Count(list, "<dt>"); n != 9 {
		t.Errorf("the list has %d rows, want 9: an entry with nothing to show must leave none", n)
	}
	for name, specs := range map[string]interface{}{"no field": nil, "no specifications": []interface{}{}, "no values": []interface{}{spec("empty", "Empty", "single_line_text_field", false, "")}} {
		if strings.Contains(render(specs), "data-product-specifications") {
			t.Errorf("%s: the page shows an empty specifications block", name)
		}
	}
}
