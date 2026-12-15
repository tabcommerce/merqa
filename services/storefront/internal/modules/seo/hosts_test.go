package seo

import (
	"context"
	"encoding/xml"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/storeapi"
)

// domainDirectory: the primary market on the store's main host and the EU
// market on its own verified domain.
func domainDirectory() *data.MarketDirectory {
	return &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Paths: []data.MarketPath{{Locale: "en_US", Prefix: ""}, {Locale: "fr_FR", Prefix: "/fr"}}},
		{ID: "eu", Domain: "shop.de", Paths: []data.MarketPath{{Locale: "de_DE", Prefix: "/eu"}, {Locale: "en_GB", Prefix: "/eu/en"}}},
	}}
}

func domainBridge() *fakeCatalog {
	return &fakeCatalog{
		counts: map[string]map[string]int{
			"us.en_US": {"pages": 1, "products": 1},
			"us.fr_FR": {"pages": 1},
			"eu.de_DE": {"pages": 1, "products": 2},
			"eu.en_GB": {"pages": 1},
		},
		entries: map[string][]storeapi.SitemapEntry{
			"eu.de_DE pages 1": {{URL: "/eu/"}},
			"us.fr_FR pages 1": {{URL: "/fr/"}},
		},
	}
}

func indexLocs(t *testing.T, body []byte) string {
	t.Helper()
	var idx sitemapIndex
	if err := xml.Unmarshal(body, &idx); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range idx.Sitemaps {
		got = append(got, s.Loc)
	}
	return strings.Join(got, "\n")
}

func TestSitemapIndexListsOnlyTheMarketsOfItsHost(t *testing.T) {
	svc := newService(t, domainBridge(), domainDirectory())
	ctx, store := context.Background(), uuid.New()

	main, err := svc.Index(ctx, store, "https://shop.test")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := indexLocs(t, main), "https://shop.test/sitemap_pages_1.xml\nhttps://shop.test/sitemap_products_1.xml\nhttps://shop.test/fr/sitemap_pages_1.xml"; got != want {
		t.Fatalf("main host index:\n%s\nwant:\n%s", got, want)
	}

	own, err := svc.Index(ctx, store, "https://shop.de")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := indexLocs(t, own), "https://shop.de/eu/sitemap_pages_1.xml\nhttps://shop.de/eu/sitemap_products_1.xml\nhttps://shop.de/eu/en/sitemap_pages_1.xml"; got != want {
		t.Fatalf("market domain index:\n%s\nwant:\n%s", got, want)
	}

	// A development host with a port is the same host.
	dev, err := svc.Index(ctx, store, "http://shop.de:8080")
	if err != nil || !strings.Contains(string(dev), "<loc>https://shop.de/eu/sitemap_pages_1.xml</loc>") || strings.Contains(string(dev), "/fr/") {
		t.Fatalf("host with port: %s %v", dev, err)
	}
}

func TestRobotsDisallowsOnlyThePathsOfItsHost(t *testing.T) {
	svc := newService(t, domainBridge(), domainDirectory())
	ctx, store := context.Background(), uuid.New()

	main, err := svc.Robots(ctx, store, "https://shop.test", true)
	if err != nil {
		t.Fatal(err)
	}
	private := func(prefixes ...string) string {
		var b strings.Builder
		for _, prefix := range prefixes {
			for _, p := range []string{"/cart", "/checkout", "/checkouts/", "/account", "/search"} {
				b.WriteString("Disallow: " + prefix + p + "\n")
			}
		}
		return b.String()
	}
	want := "User-agent: *\n" + private("", "/fr") +
		"Disallow: /__merqa/\n\nSitemap: https://shop.test/sitemap.xml\n"
	if string(main) != want {
		t.Fatalf("main host robots:\n%s\nwant:\n%s", main, want)
	}

	own, err := svc.Robots(ctx, store, "https://shop.de", true)
	if err != nil {
		t.Fatal(err)
	}
	want = "User-agent: *\n" + private("/eu", "/eu/en") +
		"Disallow: /__merqa/\n\nSitemap: https://shop.de/sitemap.xml\n"
	if string(own) != want {
		t.Fatalf("market domain robots:\n%s\nwant:\n%s", own, want)
	}
}

func TestSitemapPageAnswersOnlyOnItsHost(t *testing.T) {
	svc := newService(t, domainBridge(), domainDirectory())
	ctx, store := context.Background(), uuid.New()

	eu, ok, err := svc.Locate(ctx, store, "/eu/sitemap_pages_1.xml")
	if err != nil || !ok {
		t.Fatalf("locate eu: %v %v", ok, err)
	}
	body, err := svc.Sitemap(ctx, store, "https://shop.de", eu)
	if err != nil || !strings.Contains(string(body), "<loc>https://shop.de/eu/</loc>") {
		t.Fatalf("eu page on its domain: %s %v", body, err)
	}
	if _, err := svc.Sitemap(ctx, store, "https://shop.test", eu); !errors.Is(err, ErrNotFound) {
		t.Fatalf("eu page on the main host: %v", err)
	}

	fr, _, _ := svc.Locate(ctx, store, "/fr/sitemap_pages_1.xml")
	if _, err := svc.Sitemap(ctx, store, "https://shop.de", fr); !errors.Is(err, ErrNotFound) {
		t.Fatalf("main-host page on the market domain: %v", err)
	}
	if body, err := svc.Sitemap(ctx, store, "https://shop.test", fr); err != nil || !strings.Contains(string(body), "<loc>https://shop.test/fr/</loc>") {
		t.Fatalf("main-host page on the main host: %s %v", body, err)
	}
}

func TestPrimaryMarketDomainCarriesMarketsWithoutDomain(t *testing.T) {
	// The primary market itself is on a verified domain: markets without a
	// domain of their own are listed with it, never on no host at all.
	dir := &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Domain: "shop.com", Paths: []data.MarketPath{{Locale: "en_US", Prefix: ""}}},
		{ID: "ca", Paths: []data.MarketPath{{Locale: "fr_CA", Prefix: "/ca"}}},
		{ID: "eu", Domain: "shop.de", Paths: []data.MarketPath{{Locale: "de_DE", Prefix: "/eu"}}},
	}}
	f := &fakeCatalog{counts: map[string]map[string]int{
		"us.en_US": {"pages": 1}, "ca.fr_CA": {"pages": 1}, "eu.de_DE": {"pages": 1},
	}}
	svc := newService(t, f, dir)
	ctx, store := context.Background(), uuid.New()
	primary, err := svc.Index(ctx, store, "https://shop.com")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := indexLocs(t, primary), "https://shop.com/sitemap_pages_1.xml\nhttps://shop.com/ca/sitemap_pages_1.xml"; got != want {
		t.Fatalf("primary market domain:\n%s\nwant:\n%s", got, want)
	}
	other, err := svc.Index(ctx, store, "https://shop-platform.test")
	if err != nil {
		t.Fatal(err)
	}
	if got := indexLocs(t, other); got != "" {
		t.Fatalf("a host no market lives on lists nothing, got:\n%s", got)
	}
}
