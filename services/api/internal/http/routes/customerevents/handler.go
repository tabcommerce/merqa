// Package customerevents exposes the store's customer-event destinations under
// /api/v1/customer-events (packages/contracts/customer-events.md).
package customerevents

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customerevents"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/metagraph"
)

var tags = []string{"customer-events"}

type Handler struct{ events *customerevents.Service }

func NewHandler(s *customerevents.Service) *Handler { return &Handler{events: s} }

func (h *Handler) Register(api huma.API) {
	h.registerTagManager(api)
	h.registerMeta(api)
}

type emptyOutput struct {
	CacheControl string `header:"Cache-Control"`
}

type tagConfig struct {
	ContainerID string `json:"container_id" maxLength:"24"`
}
type tagInput struct{ Body tagConfig }
type tagOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[tagConfig]
}

func (h *Handler) registerTagManager(api huma.API) {
	const path = "/api/v1/customer-events/google-tag-manager"
	errs := []int{401, 403, 422}
	huma.Register(api, huma.Operation{OperationID: "getGoogleTagManager", Method: "GET", Path: path, Tags: tags, Errors: errs, Summary: "Get this store's tag container"}, h.tag)
	huma.Register(api, huma.Operation{OperationID: "saveGoogleTagManager", Method: "PUT", Path: path, Tags: tags, Errors: errs, Summary: "Set or clear the storefront tag container"}, h.saveTag)
}

func (h *Handler) tag(ctx context.Context, _ *struct{}) (*tagOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	id, err := h.events.Tag(ctx, store)
	if err != nil {
		return nil, err
	}
	return &tagOutput{"private, no-store", platformhttp.Data(tagConfig{id})}, nil
}

func (h *Handler) saveTag(ctx context.Context, in *tagInput) (*tagOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	id, err := h.events.SaveTag(ctx, store, in.Body.ContainerID)
	if errors.Is(err, customerevents.ErrContainer) {
		return nil, platformhttp.NewHumaError(422, "google_invalid_input", err.Error())
	}
	if err != nil {
		return nil, err
	}
	return &tagOutput{"private, no-store", platformhttp.Data(tagConfig{id})}, nil
}

func mapError(err error) error {
	status, code, message := 502, "meta_unavailable", "Meta could not complete this request. Try again."
	switch {
	case errors.Is(err, customerevents.ErrCredential):
		status, code, message = 422, "meta_dataset_refused", err.Error()
	case errors.Is(err, customerevents.ErrChanged):
		status, code, message = 409, "meta_settings_changed", err.Error()
	case errors.Is(err, customerevents.ErrConfig):
		status, code, message = 503, "meta_not_configured", err.Error()
	case errors.Is(err, metagraph.ErrRateLimited), errors.Is(err, metagraph.ErrUnavailable), errors.Is(err, metagraph.ErrRejected):
	default:
		// Not Meta's answer (a database error): the API logs it as a 500.
		return err
	}
	return platformhttp.NewHumaError(status, code, message)
}
