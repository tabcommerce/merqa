package externalapps

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/externalapps"
	platformhttp "tabcommerce.io/platform/http"
)

type LaunchExternalAppRequest struct {
	ExpectedRevision int64  `json:"expected_revision" minimum:"1"`
	Nonce            string `json:"nonce" pattern:"^[A-Za-z0-9_-]{43}$"`
}

func (h *Handler) RegisterLaunch(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listAppEntries", Method: "GET", Path: "/api/v1/external-apps/entries",
		Tags: []string{"external-apps"}, Summary: "List embedded app entries available to the signed-in member",
		Errors: []int{401, 403, 503},
	}, func(ctx context.Context, _ *struct{}) (*output[[]module.AppEntry], error) {
		a, err := identity.Access(ctx)
		if err != nil {
			return nil, err
		}
		if _, ok := identity.Session(ctx); !ok || !a.Can("external_apps.use") {
			return nil, appPermissionError()
		}
		return answer(h.service.Entries(ctx, a.Role, a.Permissions))
	})
	huma.Register(api, huma.Operation{
		OperationID: "launchExternalApp", Method: "POST", Path: "/api/v1/external-apps/{id}/launch",
		Tags: []string{"external-apps"}, Summary: "Issue a short-lived signed ID token for an approved embedded app",
		MaxBodyBytes: 1024, Errors: []int{401, 403, 404, 409, 422, 503},
	}, func(ctx context.Context, in *struct {
		ID   uuid.UUID `path:"id"`
		Body LaunchExternalAppRequest
	}) (*output[module.AppLaunch], error) {
		a, err := identity.Access(ctx)
		if err != nil {
			return nil, err
		}
		login, ok := identity.Session(ctx)
		if !ok || !a.Can("external_apps.use") {
			return nil, appPermissionError()
		}
		result, err := h.service.Launch(ctx, module.LaunchRequest{
			UserID: a.UserID, StoreID: a.StoreID, InstallationID: in.ID, Login: login, Nonce: in.Body.Nonce, ExpectedRevision: in.Body.ExpectedRevision,
		})
		switch {
		case errors.Is(err, module.ErrInvalidGrant):
			return nil, platformhttp.NewHumaError(422, "invalid_nonce", "Send a fresh launch challenge")
		case errors.Is(err, module.ErrEmbed):
			return nil, platformhttp.NewHumaError(409, "app_embed_unavailable", err.Error())
		case errors.Is(err, module.ErrOwner):
			return nil, appPermissionError()
		case err != nil && !errors.Is(err, module.ErrConflict) && !errors.Is(err, module.ErrNotFound):
			return nil, huma.Error503ServiceUnavailable("App login unavailable")
		}
		return answer(result, err)
	})
}

func appPermissionError() error {
	return platformhttp.NewHumaError(403, "permission_required", "A signed-in member with access to this app is required")
}
