package storefront

import (
	"encoding/json"
	"tabcommerce.io/domain/storefront/data"
	"testing"
)

func TestInheritedMarketDomains(t *testing.T) {
	var dir data.MarketDirectory
	if err := json.Unmarshal([]byte(`{"markets":[{"id":"fr","parent_id":"eu","countries":["FR"],"domain":"eu.example.com","paths":[{"prefix":"/fr"}]},{"id":"eu","countries":["FR","DE"],"domain":"eu.example.com","paths":[{"prefix":"/eu"}]}]}`), &dir); err != nil {
		t.Fatal(err)
	}
	if got := MarketDomainHome(&dir, "eu.example.com"); got != "/eu/" {
		t.Fatalf("root resolved to child: %s", got)
	}
	dir.Markets = append([]data.Market{{ID: "default", Primary: true, Countries: []string{"FR", "US"}, Paths: []data.MarketPath{{Prefix: ""}}}}, dir.Markets...)
	// Deliberately put the broader region first: recommendation is independent of list order.
	dir.Markets[1], dir.Markets[2] = dir.Markets[2], dir.Markets[1]
	if got := RecommendMarket(&dir, "FR", "/"); got == nil || got.Market != "fr" {
		t.Fatalf("recommendation must choose the smallest region: %#v", got)
	}
	if got := RecommendMarket(&dir, "FR", "/eu/"); got != nil {
		t.Fatal("explicit market must remain authoritative")
	}
}

func TestInactiveMarketAccountRedirect(t *testing.T) {
	dir := &data.MarketDirectory{InactivePrefixes: []string{"/ca", "/ca/fr"}}
	for _, tc := range []struct{ path, want string }{{"/ca/account", "/account"}, {"/ca/fr/checkouts/pay", "/checkouts/pay"}, {"/ca/products/item", ""}, {"/california/account", ""}} {
		if got := InactiveAccountRedirect(dir, tc.path); got != tc.want {
			t.Errorf("%s: %q", tc.path, got)
		}
	}
}

// The directory lists storefront markets only, each with its covered countries
// (market-inheritance.md "Storefront markets and destinations"): a visitor from
// a shipping-only market's country is recommended that market's storefront.
func TestRecommendMarketUsesCoveredCountries(t *testing.T) {
	var dir data.MarketDirectory
	// default covers US and the unassigned CA (shipping-only "ca" is not listed);
	// eu covers AT through shipping-only "austria"; fr is a nested storefront
	// covering MC through shipping-only "monaco", so eu no longer lists FR or MC.
	if err := json.Unmarshal([]byte(`{"markets":[
		{"id":"fr","name":"France","parent_id":"eu","currency":"EUR","countries":["FR","MC"],"paths":[{"locale":"fr_FR","prefix":"/fr"}]},
		{"id":"default","name":"Default","primary":true,"currency":"USD","countries":["US","CA"],"paths":[{"locale":"en_US","prefix":""}]},
		{"id":"eu","name":"Europe","currency":"EUR","countries":["DE","AT"],"paths":[{"locale":"de_DE","prefix":"/eu"},{"locale":"en_US","prefix":"/eu/en"}]}
	]}`), &dir); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ country, want, url string }{
		{"AT", "eu", "/eu/"},
		{"DE", "eu", "/eu/"},
		{"MC", "fr", "/fr/"},
		{"FR", "fr", "/fr/"},
		// Already on its storefront: a shipping-only child of the primary, or an unassigned country.
		{"CA", "", ""},
		{"JP", "", ""},
	} {
		got := RecommendMarket(&dir, tc.country, "/")
		if tc.want == "" {
			if got != nil {
				t.Errorf("%s: recommended %#v on its own storefront", tc.country, got)
			}
			continue
		}
		if got == nil || got.Market != tc.want || got.URL != tc.url {
			t.Errorf("%s: %#v, want %s at %s", tc.country, got, tc.want, tc.url)
		}
	}
}

func TestRetiredPrefixRedirect(t *testing.T) {
	dir := &data.MarketDirectory{
		Markets:         []data.Market{{ID: "us", Primary: true, Paths: []data.MarketPath{{Locale: "en_US", Prefix: ""}, {Locale: "fr_FR", Prefix: "/fr"}}}, {ID: "eu", Paths: []data.MarketPath{{Locale: "de_DE", Prefix: "/eu"}}}},
		RetiredPrefixes: []data.RetiredPrefix{{Prefix: "/intl", Target: ""}, {Prefix: "/intl/fr", Target: "/fr"}, {Prefix: "/eu/de", Target: "//evil.example"}},
	}
	for _, tc := range []struct{ path, want string }{
		{"/intl", "/"}, {"/intl/fr", "/fr/"}, {"/intl/fr/products/hat", "/fr/products/hat"}, {"/intl/de/", "/de/"},
		{"/international/", ""}, {"/fr/", ""}, {"/eu/", ""},
		// A target that is not a local path never leaves the store.
		{"/eu/de/x/", "/x/"},
	} {
		if got := RetiredPrefixRedirect(dir, tc.path); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.path, got, tc.want)
		}
	}
	// An active prefix at least as long as the retired one wins.
	dir.Markets = append(dir.Markets, data.Market{ID: "intl-fr", Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/intl/fr"}}})
	if got := RetiredPrefixRedirect(dir, "/intl/fr/x/"); got != "" {
		t.Errorf("active prefix shadowed: %q", got)
	}
}

// A path the browser would read as another host ("//evil.example",
// "/\evil.example", or with a tab the URL parser drops) never comes back as a
// redirect target, whether or not the market has its own domain.
func TestCanonicalMarketURLRejectsSchemeRelativePath(t *testing.T) {
	dir := &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Domain: "shop.example.com", Paths: []data.MarketPath{{Prefix: ""}}},
		{ID: "eu", Paths: []data.MarketPath{{Prefix: "/eu"}}},
	}}
	for _, market := range []string{"us", "eu", "missing"} {
		for _, path := range []string{"//evil.example/x", `/\evil.example/x`, "/\t/evil.example/x", "evil.example", ""} {
			if got := CanonicalMarketURL(dir, market, path); got != "" {
				t.Errorf("%s %q -> %q, want no URL", market, path, got)
			}
		}
	}
	if got := CanonicalMarketURL(dir, "us", "/product/tee/"); got != "https://shop.example.com/product/tee/" {
		t.Errorf("domain market: %q", got)
	}
	if got := CanonicalMarketURL(dir, "eu", "/eu/product/tee/"); got != "/eu/product/tee/" {
		t.Errorf("path market: %q", got)
	}
}
