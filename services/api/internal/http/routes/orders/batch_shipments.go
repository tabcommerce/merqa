package orders

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) registerBatchShipments(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "previewOrderShipments", Method: http.MethodPost, Path: "/api/v1/orders/shipments-preview", Summary: "Review pending quantities for up to 25 orders", Tags: []string{"orders"}}, h.previewShipments)
	huma.Register(api, huma.Operation{OperationID: "createOrderShipments", Method: http.MethodPost, Path: "/api/v1/orders/shipments-batch", Summary: "Create reviewed shipments with durable operation identity", Tags: []string{"orders"}}, h.batchShipments)
}
func (h *Handler) previewShipments(ctx context.Context, in *shipmentPreviewInput) (*shipmentPreviewOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.PreviewShipments(ctx, store, in.Body.IDs)
	if err != nil {
		return nil, mapError(err)
	}
	return &shipmentPreviewOutput{Body: platformhttp.Data(OrderShipmentPreview(out))}, nil
}
func (h *Handler) batchShipments(ctx context.Context, in *batchShipmentInput) (*batchShipmentOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.BatchShipments(ctx, actor, orders.BatchShipmentInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &batchShipmentOutput{Body: platformhttp.Data(OrderBatchShipmentResult(out))}, nil
}
