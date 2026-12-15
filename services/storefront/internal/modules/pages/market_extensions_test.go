package pages

import (
	"context"
	"net/url"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
)

func TestMarketDomainRoutingAndPrivateRecommendations(t *testing.T) {
	dir := &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Countries: []string{"US"}, Paths: []data.MarketPath{{Locale: "en_US"}}},
		{ID: "eu", Domain: "eu.example.com", Countries: []string{"DE"}, Paths: []data.MarketPath{{Locale: "de_DE", Prefix: "/eu"}}},
	}}
	s := New(Deps{Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) { return dir, nil }})
	ctx := context.Background()
	id := uuid.New()
	for _, tc := range []struct {
		origin, path, want string
		fresh              bool
	}{
		{"https://eu.example.com", "/", "/eu/", false},
		{"https://main.example.com", "/eu/product/tee/", "https://eu.example.com/eu/product/tee/?color=red", false},
		{"https://private.preview.test", "/eu/product/tee/", "", true},
	} {
		query := url.Values{}
		if tc.path != "/" {
			query.Set("color", "red")
		}
		loc, redirect, err := s.locate(ctx, Request{StoreID: id, Origin: tc.origin, Path: tc.path, Query: query, Fresh: tc.fresh})
		if err != nil || redirect != tc.want {
			t.Fatalf("%s%s -> %s %v", tc.origin, tc.path, redirect, err)
		}
		if tc.fresh && loc.sel.Market.Domain != "" {
			t.Fatal("preview links can escape to live domains")
		}
	}
	for _, path := range []string{"/checkout", "/cart", "/account", "/eu/"} {
		result, err := s.RecommendMarket(ctx, id, "DE", path)
		if err != nil || result != nil {
			t.Fatalf("recommendation on %s: %+v %v", path, result, err)
		}
	}
	result, err := s.RecommendMarket(ctx, id, "DE", "/")
	if err != nil || result == nil || result.Market != "eu" {
		t.Fatalf("no suggestion: %+v %v", result, err)
	}
}

// SF2-08: on a host other than the market's domain, a scheme-relative path
// is a missing page, never a redirect to another origin.
func TestMarketDomainRedirectStaysOnOrigin(t *testing.T) {
	dir := &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Domain: "shop.example.com", Countries: []string{"US"}, Paths: []data.MarketPath{{Locale: "en_US"}}},
	}}
	s := New(Deps{Markets: func(context.Context, uuid.UUID) (*data.MarketDirectory, error) { return dir, nil }})
	for _, path := range []string{"//evil.example/x", `/\evil.example/x`} {
		loc, redirect, err := s.locate(context.Background(), Request{StoreID: uuid.New(), Origin: "https://alias.example.com", Path: path, Query: url.Values{"a": {"1"}}})
		if err != nil || redirect != "" || loc.ok {
			t.Fatalf("%s -> redirect %q ok %v err %v, want a missing page", path, redirect, loc.ok, err)
		}
	}
	_, redirect, err := s.locate(context.Background(), Request{StoreID: uuid.New(), Origin: "https://alias.example.com", Path: "/product/tee/"})
	if err != nil || redirect != "https://shop.example.com/product/tee/" {
		t.Fatalf("canonical redirect lost: %q %v", redirect, err)
	}
}
