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

type urlset struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"url"`
}

type sitemapIndex struct {
	Sitemaps []struct {
		Loc string `xml:"loc"`
	} `xml:"sitemap"`
}

func TestSitemapIndexListsEveryMarketLanguage(t *testing.T) {
	f := &fakeCatalog{counts: map[string]map[string]int{
		"us.en_US": {"pages": 3, "products": 1001, "collections": 2, "articles": 0},
		"us.fr_FR": {"pages": 3, "products": 1, "collections": 0, "articles": 0},
		"eu.de_DE": {"pages": 1, "products": 0, "collections": 0, "articles": 500},
	}}
	svc := newService(t, f, directory())
	body, err := svc.Index(context.Background(), uuid.New(), "https://shop.test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(body), xml.Header) || !strings.Contains(string(body), `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`) {
		t.Fatalf("not a sitemap index: %s", body)
	}
	var idx sitemapIndex
	if err := xml.Unmarshal(body, &idx); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range idx.Sitemaps {
		got = append(got, s.Loc)
	}
	want := []string{
		"https://shop.test/sitemap_pages_1.xml",
		"https://shop.test/sitemap_products_1.xml", "https://shop.test/sitemap_products_2.xml", "https://shop.test/sitemap_products_3.xml",
		"https://shop.test/sitemap_collections_1.xml",
		"https://shop.test/fr/sitemap_pages_1.xml", "https://shop.test/fr/sitemap_products_1.xml",
		"https://shop.test/eu/sitemap_pages_1.xml", "https://shop.test/eu/sitemap_articles_1.xml",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("index:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// A store without markets has one language at the root and sends no context.
	plain := &fakeCatalog{counts: map[string]map[string]int{"": {"pages": 1, "products": 2}}}
	body, err = newService(t, plain, &data.MarketDirectory{}).Index(context.Background(), uuid.New(), "https://plain.test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "<loc>https://plain.test/sitemap_products_1.xml</loc>") || plain.calls[0] != "  0" {
		t.Fatalf("plain store: %s %v", body, plain.calls)
	}
}

func TestSitemapPageWritesCatalogEntries(t *testing.T) {
	f := &fakeCatalog{entries: map[string][]storeapi.SitemapEntry{
		"us.fr_FR products 2": {
			{URL: "/fr/product/lampe-&-co/", UpdatedAt: ptr("2026-10-20T08:00:00Z")},
			{URL: "/fr/product/chaise/", UpdatedAt: nil},
			{URL: "https://media.example/elsewhere/", UpdatedAt: nil},
		},
	}}
	svc := newService(t, f, directory())
	ctx, store := context.Background(), uuid.New()
	file, ok, err := svc.Locate(ctx, store, "/fr/sitemap_products_2.xml")
	if err != nil || !ok || file.Kind != "products" || file.Page != 2 || file.Selection.Prefix != "/fr" {
		t.Fatalf("locate: %+v %v %v", file, ok, err)
	}
	body, err := svc.Sitemap(ctx, store, "https://shop.test", file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "<loc>https://shop.test/fr/product/lampe-&amp;-co/</loc>") {
		t.Fatalf("loc not escaped: %s", body)
	}
	var set urlset
	if err := xml.Unmarshal(body, &set); err != nil {
		t.Fatal(err)
	}
	if len(set.URLs) != 3 || set.URLs[0].LastMod != "2026-10-20T08:00:00Z" || set.URLs[1].LastMod != "" || set.URLs[2].Loc != "https://media.example/elsewhere/" {
		t.Fatalf("urls: %+v", set.URLs)
	}
	if strings.Contains(string(body), "<lastmod></lastmod>") {
		t.Fatal("an unknown lastmod is left out, not empty")
	}
	if last := f.calls[len(f.calls)-1]; last != "us.fr_FR products 2" {
		t.Fatalf("catalog call: %s", last)
	}
}

func TestSitemapRefusals(t *testing.T) {
	svc := newService(t, &fakeCatalog{}, directory())
	ctx, store := context.Background(), uuid.New()
	for _, path := range []string{
		"/sitemap_menus_1.xml", "/sitemap_products_0.xml", "/sitemap_products_01.xml", "/sitemap_products.xml",
		"/sitemap_products_1.xml.gz", "/fr/sitemap.xml", "/feeds/google.xml", "/eu/feeds/google.xml", "/products/sitemap_products_1.xml",
	} {
		if _, ok, err := svc.Locate(ctx, store, path); ok || err != nil {
			t.Errorf("%s: located (%v, %v)", path, ok, err)
		}
	}
	if file, ok, _ := svc.Locate(ctx, store, "/eu/sitemap_pages_1.xml"); !ok || file.Selection.Market.ID != "eu" {
		t.Fatalf("eu sitemap: %+v %v", file, ok)
	}
	file, _, _ := svc.Locate(ctx, store, "/sitemap_products_9.xml")
	if _, err := svc.Sitemap(ctx, store, "https://shop.test", file); !errors.Is(err, ErrNotFound) {
		t.Fatalf("past the end: %v", err)
	}
	down := newService(t, &fakeCatalog{fail: errors.New("database unavailable")}, directory())
	if _, err := down.Sitemap(ctx, store, "https://shop.test", file); !errors.Is(err, ErrUpstream) {
		t.Fatalf("catalog failure: %v", err)
	}
	if _, err := down.Index(ctx, store, "https://shop.test"); !errors.Is(err, ErrUpstream) {
		t.Fatalf("index catalog failure: %v", err)
	}
}
