package markets

import (
	"testing"

	"tabcommerce.io/domain/storefront/data"
)

func directory() *data.MarketDirectory {
	return &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Languages: []string{"en_US", "fr_FR"}, Paths: []data.MarketPath{{Locale: "en_US", Prefix: ""}, {Locale: "fr_FR", Prefix: "/fr"}}},
		{ID: "eu", Languages: []string{"fr_FR", "de_DE"}, Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/eu"}, {Locale: "de_DE", Prefix: "/eu/de"}}},
	}}
}

func TestResolveTakesTheLongestPrefix(t *testing.T) {
	cases := []struct {
		path, market, locale, prefix, rest, redirect string
	}{
		{"/", "us", "en_US", "", "/", ""},
		{"/product/tee/", "us", "en_US", "", "/product/tee/", ""},
		{"/fr/", "us", "fr_FR", "/fr", "/", ""},
		{"/fr/product/tee/", "us", "fr_FR", "/fr", "/product/tee/", ""},
		{"/eu/de/product/tee/", "eu", "de_DE", "/eu/de", "/product/tee/", ""},
		{"/eu/product/tee/", "eu", "fr_FR", "/eu", "/product/tee/", ""},
		{"/eu", "eu", "fr_FR", "/eu", "", "/eu/"},
		{"/europe/", "us", "en_US", "", "/europe/", ""},
		{"/eu/deutsch/", "eu", "fr_FR", "/eu", "/deutsch/", ""},
	}
	for _, c := range cases {
		sel, rest, redirect := Resolve(directory(), c.path)
		if sel.Market.ID != c.market || sel.Locale != c.locale || sel.Prefix != c.prefix || rest != c.rest || redirect != c.redirect {
			t.Errorf("%s: got %s/%s prefix %q rest %q redirect %q", c.path, sel.Market.ID, sel.Locale, sel.Prefix, rest, redirect)
		}
	}
}

func TestStoreWithoutMarketsSendsNoContext(t *testing.T) {
	sel, rest, _ := Resolve(&data.MarketDirectory{}, "/fr/product/tee/")
	if rest != "/fr/product/tee/" || sel.Context() != (data.Context{}) {
		t.Fatalf("rest %q context %+v", rest, sel.Context())
	}
	sel, _, _ = Resolve(directory(), "/eu/de/")
	if sel.Context() != (data.Context{Market: "eu", Locale: "de_DE"}) {
		t.Fatalf("context %+v", sel.Context())
	}
}

func TestFindChecksTheMarketOffersTheLanguage(t *testing.T) {
	if sel, ok := Find(directory(), "eu", ""); !ok || sel.Locale != "fr_FR" || sel.Prefix != "/eu" {
		t.Fatalf("default language: %+v %v", sel, ok)
	}
	if _, ok := Find(directory(), "eu", "en_US"); ok {
		t.Fatal("eu does not offer en_US")
	}
	if _, ok := Find(directory(), "mars", ""); ok {
		t.Fatal("unknown market")
	}
	if sel, ok := Find(directory(), "", ""); !ok || sel.Market.ID != "us" {
		t.Fatalf("no market means the primary one: %+v", sel)
	}
}

func TestPrimaryOnlyKeepsDefaultLanguage(t *testing.T) {
	dir := directory()
	// Primary need not be first, and the empty-prefix locale need not be first.
	dir.Markets[0].Paths[0], dir.Markets[0].Paths[1] = dir.Markets[0].Paths[1], dir.Markets[0].Paths[0]
	dir.Markets[0], dir.Markets[1] = dir.Markets[1], dir.Markets[0]
	got := PrimaryOnly(dir)
	if len(got.Markets) != 1 || got.Markets[0].ID != "us" || len(got.Markets[0].Paths) != 1 || got.Markets[0].Paths[0].Locale != "en_US" || len(got.Markets[0].Languages) != 1 || got.Markets[0].Languages[0] != "en_US" {
		t.Fatalf("%+v", got)
	}
	got.Markets[0].Paths[0].Locale = "changed"
	got.Markets[0].Languages[0] = "changed"
	if len(dir.Markets) != 2 || dir.Markets[1].Paths[1].Locale != "en_US" || dir.Markets[1].Languages[0] != "en_US" {
		t.Fatal("cached input mutated")
	}
	empty := &data.MarketDirectory{}
	if len(PrimaryOnly(empty).Markets) != 0 {
		t.Fatal("empty directory changed")
	}
}
