package storefront

import (
	"testing"

	"tabcommerce.io/domain/storefront/data"
	themevalues "tabcommerce.io/themeproto/values"
)

// Option values are Shopify value drops: they print as their name, know whether
// any variant with them can be bought and which one is selected, and carry a
// swatch image from their first variant's image (Impact's card swatches).
// options_by_name finds an option by its lower-case name.
func TestOptionValuesAreShopifyDropsWithSwatches(t *testing.T) {
	p := data.Product{ID: "9", Title: "Earbuds", InStock: true,
		Options: []data.Option{{Name: "Color", Values: []string{"Green", "Black"}, ValueIDs: []string{"42", "43"}, Swatches: map[string]data.OptionSwatch{"42": {Color: "#009999", Image: "/media/mix.jpg"}}}},
		Variants: []data.Variant{
			{ID: "91", Options: []string{"Green"}, InStock: true, Image: &data.Image{Src: "https://cdn.example/green.jpg"}},
			{ID: "92", Options: []string{"Black"}, InStock: false, Image: &data.Image{Src: "https://cdn.example/black.jpg"}},
		}}
	drop := ProductDrop(p, "")
	byName, ok := drop["options_by_name"].(map[string]interface{})
	if !ok {
		t.Fatalf("options_by_name missing: %#v", drop["options_by_name"])
	}
	color, ok := byName["color"].(map[string]interface{})
	if !ok {
		t.Fatalf("color option missing: %#v", byName)
	}
	values := color["values"].([]interface{})
	green, black := values[0].(themevalues.OptionValue), values[1].(themevalues.OptionValue)
	if green["id"] != "42" || green["name"] != "Green" || green["selected"] != true || green["available"] != true || black["available"] != false || black["selected"] != false {
		t.Fatalf("values %#v %#v", green, black)
	}
	linked := green["swatch"].(map[string]interface{})
	if linked["color"] != "#009999" || linked["image"].(themevalues.Image)["src"] != "/media/mix.jpg" {
		t.Fatal(linked)
	}
	swatch, _ := black["swatch"].(map[string]interface{})
	img, _ := swatch["image"].(themevalues.Image)
	if img == nil || img["src"] != "https://cdn.example/black.jpg" {
		t.Fatalf("swatch %#v", black["swatch"])
	}
	if names, _ := drop["options"].([]interface{}); len(names) != 1 || names[0] != "Color" {
		t.Fatalf("options %#v", drop["options"])
	}
	// options_with_values carries the same drops.
	if v := drop["options_with_values"].([]interface{})[0].(map[string]interface{})["values"].([]interface{})[0].(themevalues.OptionValue); v["name"] != "Green" {
		t.Fatalf("options_with_values %#v", v)
	}
}

// source_name is what the merchant wrote, whatever language the page is in: a
// theme compares it with its settings and prints the name.
func TestOptionSourceNamesStayInTheMerchantsWords(t *testing.T) {
	listing := &data.CombinedListing{Option: "Color", Values: []data.CombinedListingValue{
		{ProductID: "9", Name: "Navy", URL: "/products/navy"}, {ProductID: "10", Name: "Brown", URL: "/products/brown"}}}
	for _, c := range []struct {
		name            string
		p               data.Product
		option, source  string
		values, sources []string
	}{
		{"translated", data.Product{ID: "9",
			Options:  []data.Option{{Name: "Farbe", Values: []string{"Schwarz", "Marineblau"}, SourceName: "Color", SourceValues: []string{"Black", "Navy"}}},
			Variants: []data.Variant{{ID: "91", Options: []string{"Marineblau"}, InStock: true}}},
			"Farbe", "Color", []string{"Schwarz", "Marineblau"}, []string{"Black", "Navy"}},
		{"source language", data.Product{ID: "9", Options: []data.Option{{Name: "Color", Values: []string{"Navy"}}}, Variants: []data.Variant{{ID: "91", Options: []string{"Navy"}}}},
			"Color", "Color", []string{"Navy"}, []string{"Navy"}},
		{"combined listing", data.Product{ID: "9", CombinedListing: listing, Options: []data.Option{{Name: "Color", Values: []string{"Navy"}}}, Variants: []data.Variant{{ID: "91", Options: []string{"Navy"}}}},
			"Color", "Color", []string{"Navy", "Brown"}, []string{"Navy", "Brown"}},
	} {
		options := ProductDrop(c.p, "")["options_with_values"].([]interface{})
		if len(options) != 1 {
			t.Fatalf("%s: %d options", c.name, len(options))
		}
		option := options[0].(map[string]interface{})
		if option["name"] != c.option || option["source_name"] != c.source {
			t.Errorf("%s: option %v, source %v", c.name, option["name"], option["source_name"])
		}
		for i, v := range option["values"].([]interface{}) {
			if drop := v.(themevalues.OptionValue); drop["name"] != c.values[i] || drop["source_name"] != c.sources[i] {
				t.Errorf("%s: value %d is %v, source %v", c.name, i, drop["name"], drop["source_name"])
			}
		}
	}
}
