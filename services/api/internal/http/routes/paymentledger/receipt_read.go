package paymentledger

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/api/internal/modules/paymentledger/reconcile"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	platformhttp "tabcommerce.io/platform/http"
)

type PaymentReceiptSummary ledger.ReceiptSummary
type PaymentCaptureReceipt ledger.CaptureReceipt
type PaymentRefundReceipt ledger.RefundReceipt

type PaymentReceiptDetail struct {
	PaymentCaptureReceipt
	Refunds platformhttp.Connection[PaymentRefundReceipt] `json:"refunds"`
}

type receiptListInput struct {
	OrderID int64  `query:"woo_order_id" minimum:"1" doc:"Original native order ID. Different source installations may use the same ID."`
	After   string `query:"after" format:"uuid" doc:"Previous receipt page's end_cursor."`
	PerPage int32  `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}

type receiptListOutput struct {
	Body platformhttp.Envelope[platformhttp.Connection[PaymentReceiptSummary]]
}

type receiptDetailInput struct {
	Receipt uuid.UUID `path:"receipt_id" format:"uuid"`
	After   string    `query:"after" pattern:"^[0-9a-f]{64}$" doc:"Previous refund page's end_cursor."`
	PerPage int32     `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}

type receiptOrderInput struct {
	Order   int64  `path:"order_id" minimum:"1"`
	After   string `query:"after" pattern:"^[0-9a-f]{64}$" doc:"Previous refund page's end_cursor."`
	PerPage int32  `query:"per_page" minimum:"1" maximum:"100" default:"25"`
}

type orderReceiptOutput struct {
	Body platformhttp.OptionalData[PaymentReceiptDetail]
}

type receiptDetailOutput struct {
	Body platformhttp.Envelope[PaymentReceiptDetail]
}

type receiptCompareInput struct {
	Receipt uuid.UUID `path:"receipt_id" format:"uuid"`
}

type receiptCompareOutput struct {
	Body platformhttp.Envelope[checkoutwire.CaptureComparison]
}

func receiptStore(ctx context.Context) (uuid.UUID, error) {
	if err := identity.Permit(ctx, "orders.read"); err != nil {
		return uuid.Nil, err
	}
	return identity.Store(ctx)
}

// RegisterReceiptReads is independent of paid enrollment and of the payments
// process. payments only hears that a reconciliation run was queued.
func RegisterReceiptReads(api huma.API, reader ledger.ReceiptReader, payments *ledger.AdminClient) {
	registerReconciliation(api, reconcile.Admin{DB: reader.DB, Wake: payments.Wake})
	op := func(id, path, summary, description string) huma.Operation {
		return huma.Operation{OperationID: id, Method: http.MethodGet, Path: "/api/v1/payment-receipts" + path,
			Summary: summary, Description: description, Tags: []string{"orders"}, Errors: []int{400, 401, 403, 404, 422, 503},
			Middlewares: huma.Middlewares{func(ctx huma.Context, next func(huma.Context)) {
				ctx.SetHeader("Cache-Control", "private, no-store")
				next(ctx)
			}},
		}
	}
	list := op("listPaymentReceipts", "", "List captured payments", "Historical receipts ordered by receipt ID. Open a receipt for current ledger balances, disputes and recorded native IDs.")
	huma.Register(api, list, func(ctx context.Context, in *receiptListInput) (*receiptListOutput, error) {
		store, err := receiptStore(ctx)
		if err != nil {
			return nil, err
		}
		rows, err := reader.List(ctx, store, in.OrderID, in.After, in.PerPage+1)
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("payment receipts unavailable")
		}
		info := platformhttp.PageInfo{StartCursor: in.After, HasPreviousPage: in.After != ""}
		if len(rows) > int(in.PerPage) {
			rows = rows[:in.PerPage]
			info.HasNextPage, info.EndCursor = true, rows[len(rows)-1].ID.String()
		}
		nodes := make([]PaymentReceiptSummary, len(rows))
		for i, row := range rows {
			nodes[i] = PaymentReceiptSummary(row)
		}
		return &receiptListOutput{platformhttp.List(nodes, info)}, nil
	})
	detail := op("getPaymentReceipt", "/{receipt_id}", "Get a captured payment and its refund receipts", "Amounts and recorded disputes come from the payment ledger. Native IDs are historical acknowledgements, not a live Woo order, stock or shipping check. Refunds are paged by public history ID; balances always cover all refunds.")
	huma.Register(api, detail, func(ctx context.Context, in *receiptDetailInput) (*receiptDetailOutput, error) {
		store, err := receiptStore(ctx)
		if err != nil {
			return nil, err
		}
		capture, rows, err := reader.Get(ctx, store, in.Receipt, in.After, in.PerPage+1)
		return receiptDetail(capture, rows, in.After, in.PerPage, err)
	})
	order := op("getPaymentReceiptByOrder", "/by-order/{order_id}", "Resolve a payment receipt by native order ID", "Uses the authenticated store and its ledger history, including while winding down. Returns null when no receipt exists. Multiple captures for this order ID require selecting a receipt by source.")
	order.Errors = []int{400, 401, 403, 409, 422, 503}
	huma.Register(api, order, func(ctx context.Context, in *receiptOrderInput) (*orderReceiptOutput, error) {
		store, err := receiptStore(ctx)
		if err != nil {
			return nil, err
		}
		capture, rows, err := reader.ByOrder(ctx, store, in.Order, in.After, in.PerPage+1)
		if errors.Is(err, ledger.ErrAmbiguousOrder) {
			return nil, huma.Error409Conflict("multiple receipts match this native order")
		}
		if errors.Is(err, ledger.ErrReceiptNotFound) {
			return &orderReceiptOutput{}, nil
		}
		detail, err := receiptDetail(capture, rows, in.After, in.PerPage, err)
		if err != nil {
			return nil, err
		}
		return &orderReceiptOutput{platformhttp.OptionalData[PaymentReceiptDetail]{Data: &detail.Body.Data}}, nil
	})
	compare := op("comparePaymentReceipt", "/{receipt_id}/comparison", "Compare a receipt with the store's order it paid for", "Read-only comparison with the native order: the same purchase, the order total equal to the capture, and the order's refunds equal to the refunds projected from this payment. Agreement does not authorize shipment, resolve discrepancies or acknowledge a projection.")
	huma.Register(api, compare, func(ctx context.Context, in *receiptCompareInput) (*receiptCompareOutput, error) {
		store, err := receiptStore(ctx)
		if err != nil {
			return nil, err
		}
		result, err := reader.Compare(ctx, store, in.Receipt)
		if errors.Is(err, ledger.ErrReceiptNotFound) {
			return nil, huma.Error404NotFound("payment receipt not found")
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("payment comparison unavailable")
		}
		return &receiptCompareOutput{platformhttp.Data(result)}, nil
	})
}

func receiptDetail(capture ledger.CaptureReceipt, rows []ledger.RefundReceipt, after string, perPage int32, err error) (*receiptDetailOutput, error) {
	if errors.Is(err, ledger.ErrReceiptNotFound) {
		return nil, huma.Error404NotFound("payment receipt not found")
	}
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("payment receipt unavailable")
	}
	info := platformhttp.PageInfo{StartCursor: after, HasPreviousPage: after != ""}
	if len(rows) > int(perPage) {
		rows = rows[:perPage]
		info.HasNextPage, info.EndCursor = true, rows[len(rows)-1].ID
	}
	nodes := make([]PaymentRefundReceipt, len(rows))
	for i, row := range rows {
		nodes[i] = PaymentRefundReceipt(row)
	}
	return &receiptDetailOutput{platformhttp.Data(PaymentReceiptDetail{PaymentCaptureReceipt(capture), platformhttp.Connection[PaymentRefundReceipt]{Nodes: nodes, PageInfo: info}})}, nil
}
