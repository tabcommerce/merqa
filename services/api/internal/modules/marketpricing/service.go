// Package markets is the EE part of markets (architecture §5.6): fixed prices,
// catalogs and price lists, and the full market save policy (paid settings,
// domains and plan limits) that replaces core's Basic policy. Market reads and
// saves live in core internal/modules/markets, on the store's markets
// document. Catalogs and their prices are the store's own rows in PostgreSQL,
// under its native origin (nativesource.OriginKey), where the product Feed and
// the Storefront read them.
package marketpricing

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/markets"
)

type (
	Market            = markets.Market
	MarketInheritance = markets.MarketInheritance
)

type Deps struct {
	Audit *audit.Log
	DB    *pgxpool.Pool
}

type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

type MarketPrice struct {
	ProductID int64   `json:"product_id" minimum:"1"`
	Price     *string `json:"price" pattern:"^[0-9]{1,12}(\\.[0-9]{1,4})?$" doc:"Fixed price in the market currency; null converts the shop price"`
}

type MarketPrices struct {
	Market string        `json:"market"`
	Prices []MarketPrice `json:"prices"`
}

func (s *Service) Prices(ctx context.Context, store uuid.UUID, market string, ids []int64) (MarketPrices, error) {
	return MarketPrices{}, ErrCatalogLegacyRoute
}

func (s *Service) SavePrices(ctx context.Context, a audit.Actor, market string, prices []MarketPrice) (MarketPrices, error) {
	return MarketPrices{}, ErrCatalogLegacyRoute
}
