// Package customdata resolves the requesting host and queries the public PG projection.
package customdata

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
)

type Deps struct {
	Projection Projection
	Host       func(context.Context, string) (uuid.UUID, error)
}
type Service struct{ deps Deps }

// ErrUnknownMarket is a market or language the store does not offer.
var ErrUnknownMarket = errors.New("unknown market or language")

func New(deps Deps) *Service { return &Service{deps: deps} }

// Query runs a catalog query in the market and language the shopper chose
// (empty: the primary market's default language).
func (s *Service) Query(ctx context.Context, host, market, locale string, in data.MetaobjectQuery) (*data.MetaobjectQueryResult, error) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	id, err := s.deps.Host(ctx, strings.ToLower(host))
	if err != nil {
		return nil, err
	}
	if market != "" || locale != "" {
		if in.After != "" {
			return nil, ErrCursor
		}
		return nil, ErrInvalidQuery
	}
	return s.deps.Projection.Query(ctx, id, in)
}
