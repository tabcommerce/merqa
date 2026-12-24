package externalapps

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/domain/placements"
	platformhttp "tabcommerce.io/platform/http"
)

func placementAnswer[T any](value T, err error) (*output[T], error) {
	switch {
	case errors.Is(err, placements.ErrOwner):
		return nil, platformhttp.NewHumaError(403, "owner_required", err.Error())
	case errors.Is(err, placements.ErrNotFound):
		return nil, platformhttp.NewHumaError(404, "external_app_not_found", err.Error())
	case errors.Is(err, placements.ErrConflict):
		return nil, platformhttp.NewHumaError(409, "external_app_conflict", err.Error())
	case errors.Is(err, placements.ErrInvalid):
		return nil, platformhttp.NewHumaError(422, "invalid_request", err.Error())
	}
	return answer(value, err)
}

func RegisterPlacements(api huma.API, s *placements.Service) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{Method: method, Path: "/api/v1/external-apps/" + path, OperationID: id, Summary: summary, Tags: []string{"external-apps"}, Errors: []int{401, 403, 404, 409, 422}, MaxBodyBytes: 64 << 10}
	}
	const path = "placements/{slot}"
	huma.Register(api, op("listAppExtensions", "GET", "extensions", "List available theme blocks and checkout notices"), func(ctx context.Context, in *struct {
		Target   string `query:"target"`
		Template string `query:"template"`
	}) (*output[[]placements.PlacementExtension], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return placementAnswer(s.Catalog(ctx, a.UserID, in.Target, in.Template))
	})
	huma.Register(api, op("getAppPlacements", "GET", path, "Read draft and published app placements"), func(ctx context.Context, in *struct {
		Slot string `path:"slot" doc:"Theme UUID or checkout"`
	}) (*output[placements.PlacementState], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return placementAnswer(s.Get(ctx, a.UserID, in.Slot))
	})
	huma.Register(api, op("updateAppPlacements", "POST", path, "Save, publish or roll back app placements"), func(ctx context.Context, in *struct {
		Slot string `path:"slot" doc:"Theme UUID or checkout"`
		Body placements.PlacementCommand
	}) (*output[placements.PlacementState], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return placementAnswer(s.Update(ctx, a.UserID, in.Slot, in.Body))
	})
	huma.Register(api, op("previewAppPlacements", "POST", path+"/preview", "Preview app placements without publishing"), func(ctx context.Context, in *struct {
		Slot string `path:"slot" doc:"Theme UUID or checkout"`
		Body placements.PlacementPreview
	}) (*output[[]placements.PlacementPreviewItem], error) {
		a, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return placementAnswer(s.Preview(ctx, a.UserID, in.Slot, in.Body))
	})
}
