package orders

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

type withdrawalListInput struct {
	Status  string `query:"status" enum:"open,handled" default:"open"`
	Page    int    `query:"page" minimum:"1" maximum:"10000" default:"1"`
	PerPage int    `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}
type withdrawalHandleInput struct {
	OrderID   int64 `query:"order_id" minimum:"1" doc:"Link the declaration to this order when handling it"`
	ReceiptID int64 `path:"receipt_id" minimum:"1"`
}
type withdrawalResponse[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

func (h *Handler) registerWithdrawals(api huma.API) {
	const path = "/api/v1/orders/unmatched-withdrawals"
	huma.Register(api, huma.Operation{OperationID: "listUnmatchedWithdrawals", Method: http.MethodGet, Path: path, Summary: "Read private unmatched withdrawal statements, newest first", Tags: []string{"orders"}, Errors: []int{401, 403, 422}}, func(ctx context.Context, in *withdrawalListInput) (*withdrawalResponse[orders.WithdrawalInbox], error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.orders.UnmatchedWithdrawals(ctx, store, orders.WithdrawalQuery{Status: in.Status, Page: in.Page, PerPage: in.PerPage})
		if err != nil {
			return nil, mapError(err)
		}
		return &withdrawalResponse[orders.WithdrawalInbox]{"private, no-store", platformhttp.Data(out)}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "handleUnmatchedWithdrawal", Method: http.MethodPost, Path: path + "/{receipt_id}/handle", Summary: "Record the first staff member to handle an unmatched declaration", Tags: []string{"orders"}, Errors: []int{401, 403, 404, 422, 503, 504}}, func(ctx context.Context, in *withdrawalHandleInput) (*withdrawalResponse[orders.WithdrawalHandling], error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.orders.HandleWithdrawal(ctx, actor, in.ReceiptID, in.OrderID)
		if err != nil {
			return nil, mapError(err)
		}
		return &withdrawalResponse[orders.WithdrawalHandling]{"private, no-store", platformhttp.Data(out)}, nil
	})
}
