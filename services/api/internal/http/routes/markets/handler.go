// Package markets is the Admin markets route family every edition serves:
// read the markets and save them under the edition's policy.
package markets

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/wooerr"
	"tabcommerce.io/api/internal/modules/markets"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *markets.Service }

func NewHandler(s *markets.Service) *Handler { return &Handler{service: s} }

type settingsOutput struct {
	Body platformhttp.Envelope[MarketSettings]
}
type readinessOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[MarketReadinessReport]
}

func (h *Handler) readiness(ctx context.Context, _ *struct{}) (*readinessOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	report, err := h.service.Readiness(ctx, store)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &readinessOutput{CacheControl: "private, no-store", Body: platformhttp.Data(readinessDTO(report))}, nil
}

type saveInput struct{ Body SaveInput }

func (h *Handler) Register(api huma.API) {
	tags := []string{"markets"}
	errs := []int{400, 401, 403, 404, 409, 422, 502, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "getMarketReadiness", Method: http.MethodGet, Path: "/api/v1/markets/readiness", Summary: "Buying prerequisites for every storefront market", Tags: tags, Errors: []int{401, 403, 500}}, h.readiness)
	huma.Register(api, huma.Operation{OperationID: "getMarkets", Method: http.MethodGet, Path: "/api/v1/markets", Summary: "Markets and picker options", Tags: tags, Errors: errs}, h.get)
	huma.Register(api, huma.Operation{OperationID: "saveMarkets", Method: http.MethodPut, Path: "/api/v1/markets", Summary: "Replace all markets when the version still matches", Description: "Fields left out of a market keep their stored values. A stale expected_version is 409 edit_conflict and changes nothing; a list the store's market rules refuse is answered with that refusal. Editions without paid markets refuse paid settings (422 market_field_unavailable).", Tags: tags, Errors: errs}, h.save)
}

func (h *Handler) get(ctx context.Context, _ *struct{}) (*settingsOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Get(ctx, store)
	if err != nil {
		return nil, wooerr.Map(err)
	}
	return &settingsOutput{Body: platformhttp.Data(settingsDTO(out))}, nil
}

func (h *Handler) save(ctx context.Context, in *saveInput) (*settingsOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Save(ctx, actor, markets.SaveInput{ExpectedVersion: in.Body.ExpectedVersion, Markets: mapDTO(in.Body.Markets, marketInput)})
	var paid *markets.PaidFieldError
	switch {
	case errors.As(err, &paid):
		return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "market_field_unavailable", paid.Error(),
			platformhttp.ErrorDetail{Field: "body.markets", Message: paid.Error(), Details: map[string]any{"market": paid.Market, "fields": paid.Fields}})
	case errors.Is(err, markets.ErrConflict):
		// The code and shape a stale save has always had (wooerr's edit_conflict).
		return nil, platformhttp.NewHumaError(http.StatusConflict, "edit_conflict", err.Error(),
			platformhttp.ErrorDetail{Field: "body.expected_version", Message: "stale"})
	case errors.Is(err, markets.ErrDisclosureChoice):
		return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_disclosure_choice", err.Error())
	case errors.Is(err, markets.ErrWithdrawalChoice):
		return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_withdrawal_choice", err.Error())
	case errors.Is(err, markets.ErrDomain):
		return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_market_domain", err.Error())
	case err != nil:
		return nil, wooerr.Map(err)
	}
	return &settingsOutput{Body: platformhttp.Data(settingsDTO(out))}, nil
}
