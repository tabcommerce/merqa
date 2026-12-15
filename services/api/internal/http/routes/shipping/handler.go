package shipping

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/shipping"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct {
	service *module.Service
	labels  *module.LabelService
}

func NewHandler(s *module.Service) *Handler { return &Handler{service: s} }

type output struct {
	Body platformhttp.Envelope[ShippingSnapshot]
}

func result(v module.Snapshot, err error) (*output, error) {
	if err != nil {
		return nil, shippingError(err)
	}
	return &output{Body: platformhttp.Data(snapshotDTO(v))}, nil
}

// shippingError maps refusals (shipping.md "Admin API"): a broken rule is 422
// invalid_shipping with the field; a stale version, and a change the store's
// setup does not allow (options of a market that follows another, a policy for
// Store default), are 409 shipping_conflict; a key reused for another change is
// 409 idempotency_conflict; an unknown market or option is 404. Anything else
// passes through as a 500 that is logged, not shown.
func shippingError(err error) error {
	var bad *module.InvalidError
	var refused *module.RefusedError
	var pickup *module.PickupUnavailableError
	switch {
	case errors.As(err, &pickup):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "pickup_unavailable", pickup.Error(),
			platformhttp.ErrorDetail{Field: "body.delivery", Message: pickup.State})
	case errors.As(err, &bad):
		return platformhttp.NewHumaError(http.StatusUnprocessableEntity, "invalid_shipping", bad.Message,
			platformhttp.ErrorDetail{Field: "body." + bad.Field, Message: bad.Message})
	case errors.Is(err, module.ErrConflict):
		return platformhttp.NewHumaError(http.StatusConflict, "shipping_conflict", err.Error(),
			platformhttp.ErrorDetail{Field: "body.expected_version", Message: "stale"})
	case errors.Is(err, module.ErrIdempotency):
		return platformhttp.NewHumaError(http.StatusConflict, "idempotency_conflict", err.Error())
	case errors.As(err, &refused):
		return platformhttp.NewHumaError(http.StatusConflict, "shipping_conflict", refused.Message)
	case errors.Is(err, module.ErrMarketNotFound), errors.Is(err, module.ErrOptionNotFound):
		return platformhttp.NewHumaError(http.StatusNotFound, "not_found", err.Error())
	}
	return err
}

func (h *Handler) WithLabels(labels *module.LabelService) *Handler { h.labels = labels; return h }

func (h *Handler) Register(api huma.API) {
	h.registerLabels(api)
	huma.Register(api, huma.Operation{OperationID: "getShipping", Method: "GET", Path: "/api/v1/shipping", Tags: []string{"shipping"}}, func(ctx context.Context, in *struct{}) (*output, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		return result(h.service.Get(ctx, store))
	})
	huma.Register(api, huma.Operation{OperationID: "changeShipping", Method: "POST", Path: "/api/v1/shipping/{action}", Tags: []string{"shipping"}, Errors: []int{400, 401, 403, 404, 409, 422, 503, 504}}, func(ctx context.Context, in *struct {
		Action string `path:"action" enum:"save-option,delete-option,reorder-options,set-policy"`
		Body   ShippingMutation
	}) (*output, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		return result(h.service.Change(ctx, actor, in.Action, mutationInput(in.Body)))
	})
}
