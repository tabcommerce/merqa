package externalapps

import (
	"context"
	"errors"
	"net/http"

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
		OperationID: "launchExternalApp", Method: "POST", Path: "/api/v1/external-apps/{id}/launch",
		Tags: []string{"external-apps"}, Summary: "Issue a one-time owner login for an approved embedded app",
		MaxBodyBytes: 1024, Errors: []int{401, 403, 404, 409, 422, 429, 503},
	}, func(ctx context.Context, in *struct {
		ID   uuid.UUID `path:"id"`
		Body LaunchExternalAppRequest
	}) (*output[module.AppLaunch], error) {
		a, err := identity.Access(ctx)
		if err != nil {
			return nil, err
		}
		login, ok := identity.Session(ctx)
		if !ok || a.Role != "owner" {
			return nil, mapError(module.ErrOwner)
		}
		result, err := h.service.Launch(ctx, module.LaunchRequest{
			UserID: a.UserID, StoreID: a.StoreID, InstallationID: in.ID, Login: login, Nonce: in.Body.Nonce, ExpectedRevision: in.Body.ExpectedRevision,
		})
		switch {
		case errors.Is(err, module.ErrInvalidGrant):
			return nil, platformhttp.NewHumaError(422, "invalid_nonce", "Send a fresh launch challenge")
		case errors.Is(err, module.ErrEmbed):
			return nil, platformhttp.NewHumaError(409, "app_embed_unavailable", err.Error())
		case errors.Is(err, module.ErrLaunchBusy):
			return nil, huma.ErrorWithHeaders(platformhttp.NewHumaError(429, "app_launch_busy", err.Error()), http.Header{"Retry-After": {"60"}})
		case err != nil && !errors.Is(err, module.ErrConflict) && !errors.Is(err, module.ErrNotFound) && !errors.Is(err, module.ErrOwner):
			return nil, huma.Error503ServiceUnavailable("App login unavailable")
		}
		return answer(result, err)
	})
}
