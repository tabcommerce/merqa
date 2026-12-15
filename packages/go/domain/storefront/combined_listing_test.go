package storefront

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto"
	themerefs "tabcommerce.io/themeproto/refs"
	themevalues "tabcommerce.io/themeproto/values"
)

// Shopify combined listings: separate products sold as one colour option. Each
// value links to its sibling product and carries its swatch.
func TestCombinedListingBecomesTheColourOption(t *testing.T) {
	swatch := &data.Image{ID: "9", Src: "https://cdn.test/navy.png", Width: 72, Height: 72}
	listing := &data.CombinedListing{Option: "Color", Values: []data.CombinedListingValue{
		{ProductID: "1", URL: "/product/navy/", Name: "Navy", InStock: false, Swatch: swatch},
		{ProductID: "2", URL: "/product/brown/", Name: "Brown", InStock: true},
	}}
	full := ProductDrop(data.Product{ID: "1", Vendor: "Master & Dynamic", TemplateSuffix: "mh40", CombinedListing: listing,
		Options:  []data.Option{{Name: "Color", Values: []string{"Navy"}}},
		Variants: []data.Variant{{ID: "11", Options: []string{"Navy"}}}}, "")
	if full["vendor"] != "Master & Dynamic" || full["template_suffix"] != "mh40" {
		t.Fatalf("vendor/template suffix %#v %#v", full["vendor"], full["template_suffix"])
	}
	options := full["options_with_values"].([]interface{})
	if len(options) != 1 {
		t.Fatalf("the matching option is replaced, not duplicated: %#v", options)
	}
	color := options[0].(map[string]interface{})
	values := color["values"].([]interface{})
	navy, brown := values[0].(themevalues.OptionValue), values[1].(themevalues.OptionValue)
	if color["selected_value"] != "Navy" || navy["selected"] != true || brown["selected"] != false || brown["product_url"] != "/product/brown/" || brown["available"] != true {
		t.Fatalf("combined option %#v", color)
	}
	if navy["swatch"] == nil || brown["swatch"] != nil {
		t.Fatalf("swatches %#v %#v", navy["swatch"], brown["swatch"])
	}
	if full["options_by_name"].(map[string]interface{})["color"] == nil {
		t.Fatal("cards and pickers look the option up by lower-case name")
	}

	// A card lists one member: it shows that member's own value only.
	summary := ProductDrop(data.Product{ID: "2", CombinedListing: listing}, "")
	cardColor := summary["options_by_name"].(map[string]interface{})["color"].(map[string]interface{})
	if cardColor["selected_value"] != "Brown" || len(cardColor["values"].([]interface{})) != 1 {
		t.Fatalf("card swatches %#v", cardColor)
	}
}

func TestListedCustomDataReachesCollectionCards(t *testing.T) {
	page := &data.PageData{Collection: &data.Collection{ID: "3", Products: []data.Product{{ID: "6"}, {ID: "7"}}}}
	rating := map[string]interface{}{"reviews": map[string]interface{}{"rating": themevalues.Metafield{"type": "rating"}}}
	page.Route.Kind, page.Route.Found = "collection", true
	page.CustomBindings = themevalues.Bindings{themerefs.ResourcesBinding: map[string]interface{}{"product:6": map[string]interface{}{"metafields": rating}}}
	out, _ := Bindings(page, Route{Kind: "collection"}, "collection", "https://shop.test", "/collection/x/")
	products := out["collection"].(map[string]interface{})["products"].([]interface{})
	if products[0].(map[string]interface{})["metafields"] == nil {
		t.Fatalf("listed card lacks its metafields: %#v", products[0])
	}
	if products[1].(map[string]interface{})["metafields"] != nil {
		t.Fatal("a card without selected values stays without metafields")
	}
}

type templateFiles map[string]string

func (f templateFiles) AssetURL(context.Context, string) string         { return "" }
func (f templateFiles) FileURL(context.Context, string) string          { return "" }
func (f templateFiles) GetIcon(context.Context, string) (string, error) { return "", nil }
func (f templateFiles) ThemeFileExists(_ context.Context, p string) (bool, error) {
	_, ok := f[p]
	return ok, nil
}
func (f templateFiles) GetThemeFile(_ context.Context, p string) ([]byte, error) {
	if v, ok := f[p]; ok {
		return []byte(v), nil
	}
	return nil, themeproto.ErrThemeFileNotFound
}
func (f templateFiles) ListFiles(_ context.Context, prefix string) ([]string, error) {
	var out []string
	for p := range f {
		if strings.HasPrefix(p, prefix) {
			out = append(out, p)
		}
	}
	return out, nil
}

func TestProductTemplateSuffixSelectsAlternateTemplate(t *testing.T) {
	reader := templateFiles{"templates/product.json": "{}", "templates/product.mh40.json": "{}", "templates/404.json": "{}"}
	route := Route{Kind: "product", Path: "/product/navy/"}
	page := &data.PageData{Product: &data.Product{ID: "1", TemplateSuffix: "mh40"}}
	page.Route.Kind, page.Route.Found = "product", true
	if got := SelectTemplate(context.Background(), reader, route, true, page, url.Values{}, false); got != "product.mh40" {
		t.Fatalf("template %q", got)
	}
	templates, _, err := Candidates(context.Background(), reader, route, true)
	if err != nil || !strings.Contains(strings.Join(templates, ","), "product.mh40") {
		t.Fatalf("candidates %v %v", templates, err)
	}
	// Assigned in another theme: this theme renders its default product template.
	page.Product.TemplateSuffix = "missing"
	if got := SelectTemplate(context.Background(), reader, route, true, page, url.Values{}, false); got != "product" {
		t.Fatalf("an assignment this theme lacks renders the default template: %q", got)
	}
}

func TestProductTagsAreAListOnEveryProduct(t *testing.T) {
	tagged := ProductDrop(data.Product{ID: "1", Tags: []string{"badge:New", "summer"}}, "")
	if tags, _ := tagged["tags"].([]interface{}); len(tags) != 2 || tags[0] != "badge:New" {
		t.Fatalf("tags %#v", tagged["tags"])
	}
	if tags, ok := ProductDrop(data.Product{ID: "2"}, "")["tags"].([]interface{}); !ok || len(tags) != 0 {
		t.Fatal("an untagged product has an empty tag list")
	}
}

// A member with several values of its own keeps them choosable; other members
// follow as links (a listing of only itself changes nothing).
func TestCombinedListingKeepsAMembersOwnValues(t *testing.T) {
	listing := &data.CombinedListing{Option: "Color", Values: []data.CombinedListingValue{
		{ProductID: "1", URL: "/product/pads/", Name: "Black", InStock: true},
		{ProductID: "2", URL: "/product/pads-navy/", Name: "Navy", InStock: true},
		{ProductID: "3", URL: "/product/pads-olive/", Name: "Olive", InStock: true},
	}}
	full := ProductDrop(data.Product{ID: "1", CombinedListing: listing,
		Options:  []data.Option{{Name: "Color", Values: []string{"Black", "Royal", "Olive"}}},
		Variants: []data.Variant{{ID: "11", Options: []string{"Black"}, InStock: true}, {ID: "12", Options: []string{"Royal"}, InStock: true}, {ID: "13", Options: []string{"Olive"}, InStock: true}}}, "")
	color := full["options_with_values"].([]interface{})[0].(map[string]interface{})
	var got []string
	for _, v := range color["values"].([]interface{}) {
		drop := v.(themevalues.OptionValue)
		got = append(got, drop["name"].(string)+"|"+func() string { u, _ := drop["product_url"].(string); return u }())
	}
	if strings.Join(got, ",") != "Black|,Royal|,Olive|,Navy|/product/pads-navy/" {
		t.Fatalf("values %v", got)
	}
}
