package seo

import (
	"reflect"
	"strings"
	"testing"

	shared "tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

func TestVisibleLocalizedAlternates(t *testing.T) {
	dir := &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Countries: []string{"US"}, Paths: []data.MarketPath{{Locale: "en_US"}, {Locale: "fr_FR", Prefix: "/fr"}}},
		{ID: "ca", Domain: "shop.ca", Countries: []string{"CA"}, Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/ca"}, {Locale: "en_CA", Prefix: "/ca/en"}}},
		{ID: "hidden", Countries: []string{"BE"}, Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/be"}}},
	}}
	visible := map[string]int{"us": 2, "ca": 1}
	slugs := map[data.Context]string{
		{Market: "us", Locale: "fr_FR"}: "chaises", {Market: "ca", Locale: "fr_FR"}: "fauteuils",
		{Market: "hidden", Locale: "fr_FR"}: "secret",
	}
	got := CatalogAlternates(dir, visible, "/products/chairs", slugs)
	want := []data.Alternate{
		{Market: "us", Locale: "en_US", Hreflang: "en-US", URL: "/products/chairs"},
		{Market: "us", Locale: "en_US", Hreflang: "x-default", URL: "/products/chairs"},
		{Market: "us", Locale: "fr_FR", Hreflang: "fr-US", URL: "/fr/products/chaises"},
		{Market: "ca", Locale: "fr_FR", Hreflang: "fr-CA", URL: "/ca/products/fauteuils"},
		{Market: "ca", Locale: "en_CA", Hreflang: "en-CA", URL: "/ca/en/products/chairs"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for _, host := range []string{"shop.ca", "nouveau.example"} {
		dir.Markets[1].Domain = host
		links := shared.HreflangLinks("https://shop.example", got, dir)
		if !strings.Contains(links, `hreflang="fr-CA" href="https://`+host+`/ca/products/fauteuils"`) {
			t.Fatalf("%s: %s", host, links)
		}
	}
}

func TestAlternatesWithoutPrimaryOrDuplicateCountryLabels(t *testing.T) {
	dir := &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Paths: []data.MarketPath{{Locale: "en_US"}}},
		{ID: "fr", Countries: []string{"FR"}, Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/fr"}}},
		{ID: "ca", Countries: []string{"CA:QC", "CA:ON"}, Paths: []data.MarketPath{{Locale: "fr_CA", Prefix: "/ca"}}},
	}}
	links := CatalogAlternates(dir, map[string]int{"ca": 1, "fr": 1}, "/products/tee", nil)
	head := shared.HreflangLinks("https://shop.test", links, dir)
	if len(links) != 2 || !strings.Contains(head, `hreflang="fr-CA"`) || !strings.Contains(head, `hreflang="fr-FR"`) || strings.Contains(head, "x-default") {
		t.Fatal(head)
	}
}
