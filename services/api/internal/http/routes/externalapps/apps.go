package externalapps

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/externalapps"
)

type ReduceExternalAppScopesRequest struct {
	ExpectedRevision int64    `json:"expected_revision"`
	Scopes           []string `json:"scopes"`
}
type UninstallExternalAppRequest struct {
	ExpectedRevision int64  `json:"expected_revision"`
	Data             string `json:"data,omitempty" enum:"retain,delete" default:"retain"`
}

func (h *Handler) registerApps(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{Method: method, Path: "/api/v1/external-apps" + path, OperationID: id, Summary: summary, Tags: []string{"external-apps"}, Errors: []int{401, 403, 404, 409, 422}, MaxBodyBytes: 64 << 10}
	}
	huma.Register(api, op("getAppWorkspace", "GET", "/workspace", "List locally installed apps and built-in connections"), h.workspace)
	huma.Register(api, op("getAppRelease", "GET", "/{id}/release", "Read the active and previous extension versions"), h.releaseStatus)
	huma.Register(api, op("changeAppRelease", "POST", "/{id}/release", "Check, pause, resume or roll back extension updates"), h.changeRelease)
	huma.Register(api, op("listExternalApps", "GET", "", "List installed and retained apps"), h.list)
	huma.Register(api, op("getExternalApp", "GET", "/{id}", "Read an installation, its subscriptions and request counts"), h.get)
	huma.Register(api, op("reduceExternalAppScopes", "PUT", "/{id}", "Reduce an installation's scopes and subscriptions"), h.reduce)
	huma.Register(api, op("uninstallExternalApp", "POST", "/{id}/uninstall", "Uninstall an app and schedule deletion of its data"), h.uninstall)
	// An enum also constrains null. Model it as a separate alternative.
	for _, name := range []string{"ExternalApp", "ExternalAppDetail"} {
		props := api.OpenAPI().Components.Schemas.Map()[name].Properties
		reason := *props["credentials_revoked_reason"]
		reason.Nullable = false
		props["credentials_revoked_reason"] = &huma.Schema{AnyOf: []*huma.Schema{&reason, {Type: "null"}}}
	}
}

func (h *Handler) list(ctx context.Context, _ *struct{}) (*output[[]module.ExternalApp], error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if a.SupportName != "" {
		return answer(h.service.InstalledForSupport(ctx))
	}
	return answer(h.service.List(ctx, a.UserID, a.StoreID))
}
func (h *Handler) get(ctx context.Context, in *struct {
	ID uuid.UUID `path:"id"`
}) (*output[module.ExternalAppDetail], error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return answer(h.service.Detail(ctx, a.UserID, a.StoreID, in.ID))
}
func (h *Handler) reduce(ctx context.Context, in *struct {
	ID   uuid.UUID `path:"id"`
	Body ReduceExternalAppScopesRequest
}) (*output[module.ExternalAppDetail], error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return answer(h.service.Reduce(ctx, a.UserID, a.StoreID, in.ID, in.Body.ExpectedRevision, in.Body.Scopes))
}
func (h *Handler) uninstall(ctx context.Context, in *struct {
	ID   uuid.UUID `path:"id"`
	Body UninstallExternalAppRequest
}) (*output[module.ExternalApp], error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return answer(h.service.Uninstall(ctx, a.UserID, in.ID, in.Body.ExpectedRevision, in.Body.Data))
}

func (h *Handler) workspace(ctx context.Context, _ *struct{}) (*output[module.AppWorkspace], error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	return answer(h.service.Workspace(ctx, a.UserID, a.StoreID))
}
func (h *Handler) releaseStatus(ctx context.Context, in *struct {
	ID uuid.UUID `path:"id"`
}) (*output[module.AppReleaseStatus], error) {
	user, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	return answer(h.service.ReleaseStatus(ctx, user, in.ID))
}

type ChangeAppReleaseRequest struct {
	IdempotencyKey     string `json:"idempotency_key" pattern:"^[!-~]{1,96}$"`
	ExpectedRevision   int64  `json:"expected_revision" minimum:"1"`
	ExpectedGeneration int64  `json:"expected_generation" minimum:"0"`
	Action             string `json:"action" enum:"check,pause,resume,rollback"`
}

func (h *Handler) changeRelease(ctx context.Context, in *struct {
	ID   uuid.UUID `path:"id"`
	Body ChangeAppReleaseRequest
}) (*output[module.AppReleaseStatus], error) {
	user, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	return answer(h.service.ChangeRelease(ctx, user, in.ID, in.Body.ExpectedRevision, in.Body.ExpectedGeneration, in.Body.Action, in.Body.IdempotencyKey))
}
