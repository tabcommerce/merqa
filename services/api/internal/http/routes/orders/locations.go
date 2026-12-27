package orders

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/orders"
)

type OrderLocationChange orders.LocationChangeInput

type locationChangeInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body OrderLocationChange
}

func (h *Handler) registerLocations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "changeOrderLocations", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/locations",
		Summary: "Move unfulfilled quantities to another location",
		Description: "Only unfulfilled planned quantity moves, to an active named location with enough stock. " +
			"Send the order's location_version as expected_version; 409 location_conflict means the order changed or the idempotency_key was reused for another change. " +
			"The store cannot move a placed order's stock yet: a valid request answers 409 capability_unavailable.",
		Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504},
	}, h.changeLocations)
}

func (h *Handler) changeLocations(ctx context.Context, in *locationChangeInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.ChangeLocations(ctx, actor, in.ID, orders.LocationChangeInput(in.Body))
	return h.visibleOrder(ctx, o, err)
}
