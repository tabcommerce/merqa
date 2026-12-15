package analytics

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/analytics"
	platformhttp "tabcommerce.io/platform/http"
)

type consentRows struct {
	Rows []module.DailyConsent `json:"rows"`
}
type consentOutput struct {
	Body platformhttp.Envelope[consentRows]
}

func (h *Handler) registerConsent(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getConsentReport", Method: http.MethodGet, Path: "/api/v1/analytics/consent", Summary: "Daily consent interactions for the last 90 UTC dates", Tags: []string{"analytics"}, Errors: []int{401, 403, 503}}, func(ctx context.Context, _ *struct{}) (*consentOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		rows, err := h.service.ConsentReport(ctx, store)
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("Consent report unavailable")
		}
		return &consentOutput{Body: platformhttp.Data(consentRows{Rows: rows})}, nil
	})
}
