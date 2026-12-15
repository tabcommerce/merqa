package seo

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
)

func TestRobots(t *testing.T) {
	quiet := &fakeCatalog{}
	svc := newService(t, quiet, directory())
	ctx := context.Background()
	got, err := svc.Robots(ctx, uuid.New(), "https://shop.test", true)
	if err != nil {
		t.Fatal(err)
	}
	want := "User-agent: *\n" +
		"Disallow: /cart\nDisallow: /checkout\nDisallow: /checkouts/\nDisallow: /account\nDisallow: /search\n" +
		"Disallow: /fr/cart\nDisallow: /fr/checkout\nDisallow: /fr/checkouts/\nDisallow: /fr/account\nDisallow: /fr/search\n" +
		"Disallow: /eu/cart\nDisallow: /eu/checkout\nDisallow: /eu/checkouts/\nDisallow: /eu/account\nDisallow: /eu/search\n" +
		"Disallow: /__merqa/\n\nSitemap: https://shop.test/sitemap.xml\n"
	if string(got) != want {
		t.Fatalf("robots:\n%s\nwant:\n%s", got, want)
	}

	got, err = newService(t, quiet, &data.MarketDirectory{}).Robots(ctx, uuid.New(), "https://plain.test", true)
	if err != nil || string(got) != "User-agent: *\nDisallow: /cart\nDisallow: /checkout\nDisallow: /checkouts/\nDisallow: /account\nDisallow: /search\nDisallow: /__merqa/\n\nSitemap: https://plain.test/sitemap.xml\n" {
		t.Fatalf("plain store: %q %v", got, err)
	}

	// The platform subdomain and preview hosts: nothing to crawl.
	closed, err := newService(t, quiet, directory()).Robots(ctx, uuid.New(), "https://demo.platform.test", false)
	if err != nil || string(closed) != "User-agent: *\nDisallow: /\n" || len(quiet.calls) != 0 {
		t.Fatalf("closed host: %q %v %v", closed, err, quiet.calls)
	}
}
