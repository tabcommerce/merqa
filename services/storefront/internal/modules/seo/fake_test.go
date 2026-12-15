package seo

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/storeapi"
)

// fakeCatalog answers sitemap summaries and pages per market language (the
// "<market>.<locale>" of the selection, "" without one).
type fakeCatalog struct {
	mu      sync.Mutex
	calls   []string
	counts  map[string]map[string]int          // context -> kind -> count
	entries map[string][]storeapi.SitemapEntry // "context kind page" -> entries
	fail    error
}

func contextOf(sel markets.Selection) string {
	if sel.Market.ID == "" {
		return ""
	}
	return sel.Market.ID + "." + sel.Locale
}

func (f *fakeCatalog) sitemap(_ context.Context, _ uuid.UUID, sel markets.Selection, kind string, page int) (*storeapi.SitemapSummary, []storeapi.SitemapEntry, error) {
	ctx := contextOf(sel)
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("%s %s %d", ctx, kind, page))
	f.mu.Unlock()
	if f.fail != nil {
		return nil, nil, f.fail
	}
	if kind == "" {
		return &storeapi.SitemapSummary{PageSize: 500, Counts: f.counts[ctx]}, nil, nil
	}
	entries, ok := f.entries[fmt.Sprintf("%s %s %d", ctx, kind, page)]
	if !ok {
		return nil, nil, storeapi.NotFound("No such page.")
	}
	return nil, entries, nil
}

// directory: a primary market with two languages and a second market.
func directory() *data.MarketDirectory {
	return &data.MarketDirectory{Markets: []data.Market{
		{ID: "us", Primary: true, Paths: []data.MarketPath{{Locale: "en_US", Prefix: ""}, {Locale: "fr_FR", Prefix: "/fr"}}},
		{ID: "eu", Paths: []data.MarketPath{{Locale: "de_DE", Prefix: "/eu"}}},
	}}
}

func newService(_ *testing.T, f *fakeCatalog, dir *data.MarketDirectory) *Service {
	return New(Deps{
		CatalogSitemap: f.sitemap,
		Markets:        func(context.Context, uuid.UUID) (*data.MarketDirectory, error) { return dir, nil },
	})
}

func ptr[T any](v T) *T { return &v }
