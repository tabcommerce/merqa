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
