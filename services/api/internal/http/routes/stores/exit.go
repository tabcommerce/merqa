package stores

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/stores"
	platformhttp "tabcommerce.io/platform/http"
)

type StoreExitState stores.ExitState
type exitOutput struct {
	Body platformhttp.Envelope[StoreExitState]
}
type exitInput struct {
	Body struct {
		NativeFallbackConfirmed bool `json:"native_fallback_confirmed" doc:"Owner has verified that the store's public DNS works independently of the platform"`
	}
}

func (h *Handler) registerExit(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "getStoreExit", Method: http.MethodGet, Path: "/api/v1/store/exit", Summary: "Read connection withdrawal progress", Tags: []string{"stores"}}, h.exitStatus)
	huma.Register(api, huma.Operation{OperationID: "requestStoreExit", Method: http.MethodPost, Path: "/api/v1/store/exit", Summary: "Request the store's disconnection from the platform", Tags: []string{"stores"}}, h.exitRequest)
}
func (h *Handler) exitStatus(ctx context.Context, _ *struct{}) (*exitOutput, error) {
	id, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.stores.Exit(ctx, id)
	if err != nil {
		return nil, mapError(err)
	}
	return &exitOutput{Body: platformhttp.Data(StoreExitState(out))}, nil
}
func (h *Handler) exitRequest(ctx context.Context, in *exitInput) (*exitOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.stores.RequestExit(ctx, actor, in.Body.NativeFallbackConfirmed)
	if err != nil {
		return nil, mapError(err)
	}
	return &exitOutput{Body: platformhttp.Data(StoreExitState(out))}, nil
}
