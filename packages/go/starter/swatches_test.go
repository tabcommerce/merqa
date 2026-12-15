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
	}
}
