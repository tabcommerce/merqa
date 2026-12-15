// Package siteverification exposes store-scoped domain verification settings.
package siteverification

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/siteverification"
	tags "tabcommerce.io/domain/siteverification"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ s *module.Service }

func NewHandler(s *module.Service) *Handler { return &Handler{s} }

type VerificationList struct {
	Tags        []module.VerificationTagRecord `json:"tags"`
	PerPlatform int                            `json:"per_platform"`
}
type AddVerificationInput struct {
	Platform string `json:"platform,omitempty" enum:"google,meta,pinterest,microsoft"`
	Value    string `json:"value" minLength:"1" maxLength:"1024"`
}
type response[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func actor(ctx context.Context) (audit.Actor, error) {
	a, err := identity.Access(ctx)
	if err != nil {
		return audit.Actor{}, err
	}
	if !a.Can("settings.manage") {
		return audit.Actor{}, platformhttp.NewHumaError(403, "permission_denied", "Domains settings permission required.")
	}
	return identity.Actor(ctx)
}
func routeError(err error) error {
	switch {
	case errors.Is(err, tags.ErrInvalid):
		return platformhttp.NewHumaError(422, "site_verification_invalid", err.Error())
	case errors.Is(err, module.ErrDuplicate):
		return platformhttp.NewHumaError(409, "site_verification_duplicate", err.Error())
	case errors.Is(err, module.ErrLimit):
		return platformhttp.NewHumaError(409, "site_verification_limit", err.Error())
	case errors.Is(err, module.ErrMissing):
		return platformhttp.NewHumaError(404, "site_verification_missing", err.Error())
	default:
		return err
	}
}
func (h *Handler) Register(api huma.API) {
	const path = "/api/v1/site-verification"
	op := func(id, method, path, summary string, status int) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"domains"}, DefaultStatus: status, Errors: []int{400, 401, 403, 404, 409, 422}}
	}
	huma.Register(api, op("listSiteVerificationTags", "GET", path, "List domain verification tags", 200), func(ctx context.Context, _ *struct{}) (*response[VerificationList], error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		rows, err := h.s.List(ctx, a.StoreID)
		if err != nil {
			return nil, err
		}
		return &response[VerificationList]{"private, no-store", platformhttp.Data(VerificationList{rows, tags.PerPlatform})}, nil
	})
	huma.Register(api, op("addSiteVerificationTag", "POST", path, "Add a domain verification tag", 201), func(ctx context.Context, in *struct{ Body AddVerificationInput }) (*response[module.VerificationTagRecord], error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		row, err := h.s.Add(ctx, a, in.Body.Platform, in.Body.Value)
		if err != nil {
			return nil, routeError(err)
		}
		return &response[module.VerificationTagRecord]{"private, no-store", platformhttp.Data(row)}, nil
	})
	huma.Register(api, op("removeSiteVerificationTag", "DELETE", path+"/{id}", "Remove a domain verification tag", 204), func(ctx context.Context, in *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{}, error) {
		a, err := actor(ctx)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, platformhttp.NewHumaError(422, "site_verification_invalid", "Invalid tag ID.")
		}
		return nil, routeError(h.s.Remove(ctx, a, id))
	})
}
