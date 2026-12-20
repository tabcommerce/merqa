package translations

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	platformhttp "tabcommerce.io/platform/http"
)

type SaveCheckoutContent struct {
	Locale          string             `json:"locale" pattern:"^[a-z]{2,3}(_[A-Z]{2})?$"`
	ExpectedVersion string             `json:"expected_version" minLength:"64" maxLength:"64"`
	Values          map[string]*string `json:"values" doc:"Checkout keys to override. Null restores the localized default."`
}

func (h *Handler) registerCheckout(api huma.API) {
	op := func(id, method, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/checkout/content", Tags: []string{"commerce"}, Summary: summary, Errors: []int{400, 401, 403, 409, 422, 503}, MaxBodyBytes: 2 << 20}
	}
	huma.Register(api, op("getCheckoutContent", http.MethodGet, "Read checkout content in the primary language"), func(ctx context.Context, _ *struct{}) (*output, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		v, err := h.service.DefaultCheckout(ctx, store)
		if err != nil {
			return nil, translationError(err)
		}
		return &output{Body: platformhttp.Data(translationDTO(v))}, nil
	})
	huma.Register(api, op("saveCheckoutContent", http.MethodPut, "Edit checkout content in the primary language"), func(ctx context.Context, in *struct{ Body SaveCheckoutContent }) (*output, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		v, err := h.service.SaveCheckout(ctx, actor, in.Body.Locale, in.Body.ExpectedVersion, in.Body.Values)
		if err != nil {
			return nil, translationError(err)
		}
		return &output{Body: platformhttp.Data(translationDTO(v))}, nil
	})
}
