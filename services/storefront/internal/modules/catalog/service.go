// Package catalog resolves the requesting host and queries the store's own catalog.
package catalog

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/bytecache"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/markets"
)

type Deps struct {
	Cart          *cart.Service
	CatalogReader commerceread.Reader
	// PublicHost resolves published store domains only; discovery never uses preview resolution.
	PublicHost func(context.Context, string) (uuid.UUID, error)
	Host       func(context.Context, string) (uuid.UUID, error)
	// Markets returns the store's market directory. Nil: no markets.
	Markets func(context.Context, uuid.UUID) (*data.MarketDirectory, error)
}
type Service struct{ deps Deps }

// ErrUnknownMarket is a market or language the store does not offer.
var ErrUnknownMarket = errors.New("unknown market or language")

// ListingCache holds rendered listings: one quarter of the 64 MiB render budget per cache,
// charged by encoded response length.
func ListingCache[T any](now func() time.Time) *bytecache.Cache[string, T] {
	return bytecache.New[string, T](bytecache.Options{MaxBytes: 16 << 20, TTL: 30 * time.Second, Now: now})
}

func New(deps Deps) *Service { return &Service{deps: deps} }

func (s *Service) selection(ctx context.Context, resolve func(context.Context, string) (uuid.UUID, error), host, market, locale string) (uuid.UUID, markets.Selection, error) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	id, err := resolve(ctx, strings.ToLower(host))
	if err != nil {
		return uuid.Nil, markets.Selection{}, err
	}
	dir := &data.MarketDirectory{}
	if s.deps.Markets != nil {
		if dir, err = s.deps.Markets(ctx, id); err != nil {
			return uuid.Nil, markets.Selection{}, err
		}
	}
	sel, ok := markets.Find(dir, market, locale)
	if !ok {
		return uuid.Nil, markets.Selection{}, ErrUnknownMarket
	}
	return id, sel, nil
}

// Query runs a catalog query in the market and language the shopper chose
// (empty: the primary market's default language). Every answer is read from
// the store's tables in one snapshot, so nothing is cached here.
func (s *Service) Query(ctx context.Context, host, market, locale string, in data.ProductQuery) (*data.ProductQueryResult, error) {
	return s.QueryForBuyer(ctx, host, market, locale, in, "", "")
}

// QueryForBuyer applies the same cart selection as a theme page.
func (s *Service) QueryForBuyer(ctx context.Context, host, market, locale string, in data.ProductQuery, token, session string) (*data.ProductQueryResult, error) {
	id, sel, err := s.selection(ctx, s.deps.Host, host, market, locale)
	if err != nil {
		return nil, err
	}
	reader := s.deps.CatalogReader
	reader.BuyerCatalog, err = s.deps.Cart.BuyerCatalog(ctx, id, token, session)
	if err != nil {
		return nil, err
	}
	return reader.Query(ctx, id, sel.Context(), in.Normalized())
}
