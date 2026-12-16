package starter_test

import (
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

// A translated page shows the same swatches as the source one: what an option is and which color a
// value names are read from the merchant's words, and the translation is only printed.
func TestTranslatedOptionsKeepTheirSwatches(t *testing.T) {
	variants := []data.Variant{{ID: "91", Options: []string{"Marineblau"}, InStock: true}, {ID: "92", Options: []string{"Waldgrün"}, InStock: true}}
	apron := storefront.ProductDrop(data.Product{ID: "9", Title: "Schürze", URL: "/de/products/apron/", InStock: true, Variants: variants,
		Options: []data.Option{{Name: "Farbe", SourceName: "Color", Values: []string{"Marineblau", "Waldgrün"}, SourceValues: []string{"Navy", "Forest Green"}}}}, "")
	b := bindings()
	b["product"] = apron
	b["collection"].(map[string]interface{})["products"] = []interface{}{apron}
	for _, template := range []string{"product", "collection"} {
		html := renderWith(t, nil, template, b)
		for _, color := range []string{"#1e2a45", "#264d39"} {
			if !strings.Contains(html, "--swatch-color: "+color) {
				t.Errorf("%s: no swatch in %s", template, color)
			}
		}
		if !strings.Contains(html, "Marineblau") || strings.Contains(html, ">Navy<") {
			t.Errorf("%s does not print the translated value", template)
		}
		if template == "collection" && !strings.Contains(html, `href="/de/products/apron/?variant=92" aria-label="Schürze · Waldgrün"`) {
			t.Error("the translated green swatch should open its own variant")
		}
	}
}

func TestCardSwatchesLinkToAvailableSizeInChosenColor(t *testing.T) {
	product := storefront.ProductDrop(data.Product{
		ID: "9", Title: "Apron", URL: "/products/apron/", InStock: true,
		Options: []data.Option{
			{Name: "Size", Values: []string{"S", "M"}},
			{Name: "Color", Values: []string{"White", "Black", "Green"}},
		},
		Variants: []data.Variant{
			{ID: "91", Options: []string{"S", "White"}, InStock: true},
			{ID: "92", Options: []string{"S", "Black"}},
			{ID: "93", Options: []string{"M", "Black"}, InStock: true},
			{ID: "94", Options: []string{"M", "Green"}},
		},
	}, "")
	b := bindings()
	b["collection"].(map[string]interface{})["products"] = []interface{}{product}
	html := renderWith(t, nil, "collection", b)
	for id, color := range map[string]string{"91": "White", "93": "Black", "94": "Green"} {
		if !strings.Contains(html, `href="/products/apron/?variant=`+id+`" aria-label="Apron · `+color+`"`) {
			t.Errorf("%s should link to variant %s", color, id)
		}
	}
}
