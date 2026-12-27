// Package markets is the EE part of markets (architecture §5.6): fixed prices,
// catalogs and price lists, and the full market save policy (paid settings,
// domains and plan limits) that replaces core's Basic policy. Market reads and
// saves live in core internal/modules/markets, on the store's markets
// document. Catalogs and their prices are the store's own rows in PostgreSQL,
// under its native origin (nativesource.OriginKey), where the product Feed and
// the Storefront read them.
package marketpricing

import (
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
