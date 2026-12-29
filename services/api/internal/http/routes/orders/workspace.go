package orders

import (
	"context"
	"github.com/danielgtaylor/huma/v2"
	"net/http"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

func (h *Handler) registerWorkspace(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}
	}
	huma.Register(api, op("queryOrderWorkspace", http.MethodGet, "/api/v1/orders/workspace", "Query order task queues before pagination"), h.workspace)
	huma.Register(api, op("getOrderViews", http.MethodGet, "/api/v1/orders/views", "Read saved order views"), h.views)
	huma.Register(api, op("saveOrderViews", http.MethodPut, "/api/v1/orders/views", "Save versioned order views"), h.saveViews)
	huma.Register(api, op("getOrderAnnotations", http.MethodGet, "/api/v1/orders/{order_id}/workspace", "Read order tags and archive intent"), h.annotations)
	huma.Register(api, op("annotateOrder", http.MethodPut, "/api/v1/orders/{order_id}/workspace", "Set order tags and archive intent"), h.annotate)
	bulk := op("bulkAnnotateOrders", http.MethodPost, "/api/v1/orders/bulk-annotations", "Add or remove tags and archive or unarchive up to 100 orders")
	bulk.Description = "Validates the whole request before any write, then writes each order under its own expected version. Every order gets one outcome (applied, conflict, not_found, rejected, unknown); there is no all-or-nothing claim. No payment, fulfillment, stock, status or email side effects."
	huma.Register(api, bulk, h.bulkAnnotate)
	slips := op("getOrderPackingSlips", http.MethodPost, "/api/v1/orders/packing-slips", "Read packing slips for up to 50 orders")
	slips.Description = "Read-only. Store name and address, and per order the ship-to and bill-to addresses, shipping method, customer note and lines with SKU and quantity (ordered less refunded). No prices. IDs that are not orders are listed in missing."
	huma.Register(api, slips, h.packingSlips)
	handle := op("handleOrderPaymentAttention", http.MethodPost, "/api/v1/orders/{order_id}/payment-attention/{attention_id}/handle", "Mark one payment situation on the order as handled")
	handle.Description = "The merchant dealt with an open payment situation (payment-attention.md). Audits the IDs and answers the order as it is now. An open dispute is decided by the payment provider and cannot be marked handled (409). No payment, refund, stock or status change."
	huma.Register(api, handle, h.handlePaymentAttention)
}
func (h *Handler) handlePaymentAttention(ctx context.Context, in *paymentAttentionHandleInput) (*orderOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	o, err := h.orders.HandlePaymentAttention(ctx, actor, in.ID, in.AttentionID)
	return h.visibleOrder(ctx, o, err)
}
func (h *Handler) bulkAnnotate(ctx context.Context, in *bulkAnnotationInput) (*bulkAnnotationOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.BulkAnnotate(ctx, actor, orders.BulkAnnotationInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &bulkAnnotationOutput{Body: platformhttp.Data(OrderBulkAnnotationResult(out))}, nil
}
func (h *Handler) packingSlips(ctx context.Context, in *packingSlipsInput) (*packingSlipsOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.PackingSlips(ctx, store, in.Body.IDs)
	if err != nil {
		return nil, mapError(err)
	}
	return &packingSlipsOutput{Body: platformhttp.Data(OrderPackingSlips(out))}, nil
}
func (h *Handler) workspace(ctx context.Context, in *workspaceInput) (*workspaceOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	if err := in.authorize(ctx); err != nil {
		return nil, err
	}
	out, err := h.orders.Workspace(ctx, store, orders.WorkspaceQuery{
		CompanyID: in.company, CompanyLocationID: in.location,
		IncludeUnmatchedWithdrawals: in.IncludeUnmatchedWithdrawals, IncludePaymentAttention: in.IncludePaymentAttention, Attention: in.Attention, Page: in.Page, PerPage: in.PerPage, Q: in.Q, Payment: in.Payment, Fulfillment: in.Fulfillment, Service: in.Service, Tag: in.Tag, After: in.After, Before: in.Before, Archived: in.Archived,
	})
	if err != nil {
		return nil, mapError(err)
	}
	return &workspaceOutput{CacheControl: "private, no-store", Body: platformhttp.Data(WorkspaceResult(out))}, nil
}
func (h *Handler) views(ctx context.Context, _ *struct{}) (*viewsOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.Views(ctx, store)
	if err != nil {
		return nil, mapError(err)
	}
	return &viewsOutput{Body: platformhttp.Data(OrderViews(out))}, nil
}
func (h *Handler) saveViews(ctx context.Context, in *viewsInput) (*viewsOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.SaveViews(ctx, actor, orders.OrderViewsInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &viewsOutput{Body: platformhttp.Data(OrderViews(out))}, nil
}
func (h *Handler) annotate(ctx context.Context, in *annotationInput) (*annotationOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if actor.SupportName != "" && in.Body.Archived {
		return nil, platformhttp.NewHumaError(403, "support_forbidden", "Support cannot archive orders")
	}
	out, err := h.orders.AnnotateOrder(ctx, actor, in.ID, orders.AnnotationInput(in.Body))
	if err != nil {
		return nil, mapError(err)
	}
	return &annotationOutput{Body: platformhttp.Data(OrderAnnotations(out))}, nil
}

func (h *Handler) annotations(ctx context.Context, in *idPath) (*annotationOutput, error) {
	store, err := identity.Store(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.Annotations(ctx, store, in.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return &annotationOutput{Body: platformhttp.Data(OrderAnnotations(out))}, nil
}
