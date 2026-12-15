package stores

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/modules/stores"
	platformhttp "tabcommerce.io/platform/http"
)

type setupRead struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[stores.SetupSettings]
}

type setupWrite struct {
	Body platformhttp.Envelope[stores.SetupResult]
}

func (h *Handler) registerSetup(api huma.API) {
	const path = "/api/v1/store/setup"
	huma.Register(api, huma.Operation{OperationID: "getStoreSetup", Method: http.MethodGet, Path: path, Summary: "Read the store's native setup settings", Tags: []string{"stores"}, Errors: []int{401, 403}}, func(ctx context.Context, _ *struct{}) (*setupRead, error) {
		user, err := identity.User(ctx)
		if err != nil {
			return nil, err
		}
		access, _ := identity.Access(ctx)
		state, err := h.stores.SetupPrefill(ctx, user, access.Can("settings.manage"))
		if errors.Is(err, stores.ErrSetupAccess) {
			return nil, platformhttp.NewHumaError(http.StatusForbidden, "permission_required", "This role cannot perform this action")
		}
		if err != nil {
			return nil, err
		}
		return &setupRead{CacheControl: "private, no-store", Body: platformhttp.Data(state)}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "updateStoreSetup", Method: http.MethodPatch, Path: path, Summary: "Apply selected native store settings", Tags: []string{"stores"}, Errors: []int{401, 403, 409, 422}}, func(ctx context.Context, in *struct{ Body stores.WizardSetupPatch }) (*setupWrite, error) {
		access, err := identity.Access(ctx)
		if err != nil {
			return nil, err
		}
		if err = identity.Permit(ctx, "settings.manage"); err != nil {
			return nil, err
		}
		result, err := h.stores.ApplySetup(ctx, access.StoreID, stores.SetupPatch{WizardSetupPatch: in.Body}, false)
		if errors.Is(err, markets.ErrConflict) {
			return nil, platformhttp.NewHumaError(http.StatusConflict, "value_conflict", "Markets changed during setup; retry the update")
		}
		if errors.Is(err, stores.ErrSetupInput) {
			field := ""
			var invalid *stores.SetupFieldError
			if errors.As(err, &invalid) {
				field = invalid.Field
			}
			return nil, platformhttp.NewHumaError(http.StatusUnprocessableEntity, "validation_failed", err.Error(), platformhttp.ErrorDetail{Field: field, Message: err.Error()})
		}
		if err != nil {
			return nil, err
		}
		return &setupWrite{Body: platformhttp.Data(result)}, nil
	})
}
