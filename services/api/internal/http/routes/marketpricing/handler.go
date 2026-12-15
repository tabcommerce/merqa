package marketpricing

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	markets "tabcommerce.io/api/internal/modules/marketpricing"
	platformhttp "tabcommerce.io/platform/http"
)

// Handler serves the EE market routes: fixed prices, catalogs and price lists.
// Market reads and saves are core (internal/http/routes/markets); EE replaces
// their policy (bootstrap markets_ee.go).
type Handler struct{ service *markets.Service }

func NewHandler(s *markets.Service) *Handler { return &Handler{service: s} }

type pricesInput struct {
	Market     string  `path:"market_id" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	ProductIDs []int64 `query:"product_ids" required:"true" minItems:"1" maxItems:"100" doc:"Products or variations, comma separated"`
}
type savePricesInput struct {
	Market string `path:"market_id" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	Body   struct {
		Prices []MarketPrice `json:"prices" minItems:"1" maxItems:"100"`
	}
}
type pricesOutput struct {
	Body platformhttp.Envelope[MarketPrices]
}

func (h *Handler) Register(api huma.API) {
	h.registerCatalogs(api)
	h.registerPriceLists(api)
	tags := []string{"markets"}
	errs := []int{400, 401, 403, 404, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "getMarketPrices", Method: http.MethodGet, Path: "/api/v1/markets/{market_id}/prices", Summary: "Fixed prices of products in a market", Tags: tags, Errors: errs}, h.prices)
	huma.Register(api, huma.Operation{OperationID: "saveMarketPrices", Method: http.MethodPut, Path: "/api/v1/markets/{market_id}/prices", Summary: "Set or clear fixed prices in a non-primary market", Tags: tags, Errors: errs}, h.savePrices)
}

func (h *Handler) prices(ctx context.Context, in *pricesInput) (*pricesOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Prices(ctx, store, in.Market, in.ProductIDs)
	if err != nil {
		return nil, priceListError(err)
	}
	return &pricesOutput{Body: platformhttp.Data(pricesDTO(out))}, nil
}

func (h *Handler) savePrices(ctx context.Context, in *savePricesInput) (*pricesOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.SavePrices(ctx, actor, in.Market, mapDTO(in.Body.Prices, func(x MarketPrice) markets.MarketPrice { return markets.MarketPrice(x) }))
	if err != nil {
		return nil, priceListError(err)
	}
	return &pricesOutput{Body: platformhttp.Data(pricesDTO(out))}, nil
}
