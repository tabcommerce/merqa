package bootstrap

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/routes"
	marketroutes "tabcommerce.io/api/internal/http/routes/marketpricing"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules"
	eemarkets "tabcommerce.io/api/internal/modules/marketpricing"
	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/svc"
)

// Markets (market-inheritance.md): the market routes save under the full policy (every setting,
// domains), and the pricing routes (fixed prices, catalogs, price lists) are added.
func init() {
	composition.Configure = append(composition.Configure, func(_ *svc.ServiceContext, options *modules.Options) {
		options.MarketPolicy = func(d markets.PolicyDeps) markets.Policy { return eemarkets.NewPolicy(d) }
	})
	// The public API's restricted GET /markets (apps.md capability catalog) reads the same markets.
	composition.PublicMarkets = func(_ *svc.ServiceContext, m *modules.Services) publicapi.MarketsReader {
		return func(ctx context.Context, store uuid.UUID) ([]publicapi.Market, error) {
			rows, err := m.Markets.Active(ctx, store)
			out := make([]publicapi.Market, 0, len(rows))
			for _, r := range rows {
				out = append(out, publicapi.Market{ID: r.ID, Name: r.Name, Currency: r.Currency, Languages: r.Languages, Primary: r.Primary})
			}
			return out, err
		}
	}
	composition.Routes = append(composition.Routes, func(sc *svc.ServiceContext, m *modules.Services) routes.Extension {
		if sc == nil {
			return marketroutes.NewHandler(nil)
		}
		return marketroutes.NewHandler(eemarkets.New(eemarkets.Deps{Audit: m.Audit, DB: sc.DB}))
	})
}
