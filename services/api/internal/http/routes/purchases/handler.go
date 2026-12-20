// Package purchases exposes the merchant's replenishment controls.
package purchases

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/purchases"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ s *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

type output[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func answer[T any](v T, err error) (*output[T], error) {
	if errors.Is(err, module.ErrConflict) {
		return nil, huma.Error409Conflict("Purchase configuration unavailable or changed")
	}
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("Purchase service unavailable")
	}
	return &output[T]{"private, no-store", platformhttp.Data(v)}, nil
}

type stopInput struct {
	ID   uuid.UUID `path:"id"`
	Body struct {
		Action  string `json:"action" enum:"pause,cancel"`
		Version int64  `json:"version" minimum:"1"`
		Reason  string `json:"reason" minLength:"1" maxLength:"1000"`
	}
}

func (h *Handler) Register(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/purchases" + path, Summary: summary, Tags: []string{"purchases"}, MaxBodyBytes: 65536}
	}
	huma.Register(api, op("getPurchaseReadiness", "GET", "/readiness", "List missing payment or notice capabilities"), func(ctx context.Context, in *struct{}) (*output[[]string], error) {
		if err := identity.Permit(ctx, "settings.manage"); err != nil {
			return nil, err
		}
		return answer(h.s.Missing(ctx), nil)
	})
	huma.Register(api, op("getPurchaseWorkspace", "GET", "", "Read purchase plans, contracts and stock forecasts"), func(ctx context.Context, in *struct {
		Offset int32 `query:"offset" minimum:"0"`
	}) (*output[module.Workspace], error) {
		if err := identity.Permit(ctx, "orders.read"); err != nil {
			return nil, err
		}
		return answer(h.s.Workspace(ctx, in.Offset))
	})
	publish := op("publishPurchasePlan", "POST", "/plans", "Create an immutable purchase plan version")
	// Allow a full set of localized plan terms without raising any other limit.
	publish.MaxBodyBytes = 1 << 20
	huma.Register(api, publish, func(ctx context.Context, in *struct{ Body module.Plan }) (*output[module.Plan], error) {
		if err := identity.Permit(ctx, "settings.manage"); err != nil {
			return nil, err
		}
		return answer(h.s.Publish(ctx, in.Body))
	})
	huma.Register(api, op("configurePurchases", "PUT", "/settings", "Configure replenishment switches"), func(ctx context.Context, in *struct{ Body module.Switches }) (*output[module.Switches], error) {
		if err := identity.Permit(ctx, "settings.manage"); err != nil {
			return nil, err
		}
		return answer(in.Body, h.s.Configure(ctx, in.Body))
	})
	huma.Register(api, op("stopPurchaseContract", "POST", "/contracts/{id}", "Pause or cancel a purchase contract"), func(ctx context.Context, in *stopInput) (*output[bool], error) {
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return answer(true, h.s.Stop(ctx, a.UserID, in.ID, in.Body.Version, in.Body.Action, in.Body.Reason))
	})
}
