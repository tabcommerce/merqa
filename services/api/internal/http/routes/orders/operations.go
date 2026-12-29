package orders

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

type OrderOperations orders.Operations
type OrderOperationInput orders.OperationInput
type OrderOperationOutcome orders.OperationOutcome
type operationsOutput struct {
	Body platformhttp.Envelope[OrderOperations]
}
type operationInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body OrderOperationInput
}
type returnOperationInput struct {
	ID       int64  `path:"order_id" minimum:"1"`
	ReturnID string `path:"return_id" format:"uuid"`
	Body     OrderOperationInput
}
type operationOutput struct {
	Body platformhttp.Envelope[OrderOperationOutcome]
}

// An optional string must distinguish an omitted JSON field from an explicit null.
type cancelRefundAmount string

func (a *cancelRefundAmount) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("refund_amount must be a positive amount or be omitted")
	}
	return json.Unmarshal(raw, (*string)(a))
}

type companyDepositInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body struct {
		Key             string `json:"key" format:"uuid"`
		ExpectedVersion string `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
		Action          string `json:"action" enum:"receive,return"`
	}
}

type cancelOrderInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body struct {
		Key             string             `json:"key" format:"uuid"`
		ExpectedVersion string             `json:"expected_version" pattern:"^[a-f0-9]{64}$"`
		RefundAmount    cancelRefundAmount `json:"refund_amount,omitempty" pattern:"^[0-9]{1,10}([.][0-9]{1,4})?$" doc:"Positive amount in order currency. Omit for no refund. Offline refunds are recorded only."`
		Restock         bool               `json:"restock" doc:"Return outstanding reduced quantities to stock"`
		NotifyCustomer  bool               `json:"notify_customer" doc:"Send the customer a cancellation email"`
		Reason          string             `json:"reason,omitempty" maxLength:"1000"`
	}
}

type restockResolutionInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body orders.RestockResolution
}

func (h *Handler) registerOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "recordCompanyDeposit", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/company-deposit",
		Summary:     "Record a company deposit received or returned offline",
		Description: "Requires orders.write and, for a return, orders.refund. Use the version from GET operations. The amount is fixed on the order. No payment provider is called.",
		Tags:        []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504},
	}, func(ctx context.Context, in *companyDepositInput) (*operationOutput, error) {
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		if in.Body.Action == "return" {
			if err := identity.Permit(ctx, "orders.refund"); err != nil {
				return nil, err
			}
		}
		return h.operate(ctx, in.ID, "deposit-"+in.Body.Action, "", OrderOperationInput{Key: in.Body.Key, ExpectedVersion: in.Body.ExpectedVersion})
	})
	huma.Register(api, huma.Operation{OperationID: "resolveOrderRefundRestock", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/refund-restocks/resolve", Summary: "Resolve a confirmed refund’s pending stock adjustment", Description: "Requires orders.write and products.write. Post the original quantities after warehouse repair or write them off with a reason. No payment is submitted.", Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, func(ctx context.Context, in *restockResolutionInput) (*operationOutput, error) {
		for _, p := range []string{"orders.write", "products.write"} {
			if err := identity.Permit(ctx, p); err != nil {
				return nil, err
			}
		}
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.orders.ResolveRefundRestock(ctx, actor, in.ID, in.Body)
		if err != nil {
			return nil, mapError(err)
		}
		return &operationOutput{Body: platformhttp.Data(OrderOperationOutcome(out))}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "cancelOrder", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/cancel", Summary: "Cancel an order with an optional refund", Description: "Use the version from GET operations. Retry with the same key and body. Recheck unknown outcomes before another write. A cancelled order with a remaining captured balance is still refundable.", Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, func(ctx context.Context, in *cancelOrderInput) (*operationOutput, error) {
		body := in.Body
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		if body.RefundAmount != "" {
			if err := identity.Permit(ctx, "orders.refund"); err != nil {
				return nil, err
			}
		}
		return h.operate(ctx, in.ID, "cancel", "", OrderOperationInput{Key: body.Key, ExpectedVersion: body.ExpectedVersion, Reason: body.Reason, Cancel: &orders.CancelOptions{RefundAmount: string(body.RefundAmount), Restock: body.Restock, NotifyCustomer: body.NotifyCustomer}})
	})
	huma.Register(api, huma.Operation{OperationID: "getOrderOperations", Method: http.MethodGet, Path: "/api/v1/orders/{order_id}/operations", Summary: "Read the order's edit, payment and return state", Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, func(ctx context.Context, in *idPath) (*operationsOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.orders.Operations(ctx, store, in.ID)
		if err != nil {
			return nil, mapError(err)
		}
		if identity.Permit(ctx, "orders.write") != nil {
			out.CanSendInvoice = false
			out.PaymentURL = ""
			out.CanReceiveDeposit = false
			out.CanReturnDeposit = false
		} else if identity.Permit(ctx, "orders.refund") != nil {
			out.CanReturnDeposit = false
		}
		if out.InvoiceNeedsCustomerRead && identity.Permit(ctx, "customers.read") != nil {
			out.CanSendInvoice = false
		}
		if _, ok := identity.Support(ctx); ok {
			out.CanReceiveDeposit = false
			out.CanReturnDeposit = false
			out.PaymentURL = ""
			out.CanMarkPaid = false
			out.CanSendInvoice = false
			out.Editable = false
			out.GatewayRefundAvailable = false
		}
		return &operationsOutput{Body: platformhttp.Data(OrderOperations(out))}, nil
	})
	for _, route := range []struct{ action, method, path, id string }{
		{"edit", http.MethodPut, "/lines", "editOrderLines"},
		{"return-authorize", http.MethodPost, "/returns", "authorizeOrderReturn"},
		{"mark-paid", http.MethodPost, "/mark-paid", "markOrderPaid"},
		{"recheck", http.MethodPost, "/operations/recheck", "recheckOrderOperation"},
		{"review", http.MethodPost, "/operations/review", "reviewOrderOperation"},
	} {
		huma.Register(api, huma.Operation{OperationID: route.id, Method: route.method, Path: "/api/v1/orders/{order_id}" + route.path, Summary: route.id, Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, func(ctx context.Context, in *operationInput) (*operationOutput, error) {
			return h.operate(ctx, in.ID, route.action, "", in.Body)
		})
	}
	huma.Register(api, huma.Operation{OperationID: "sendOrderInvoice", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/invoice", Summary: "Send the platform invoice email to the chosen recipient", Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, func(ctx context.Context, in *operationInput) (*operationOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		out, err := h.orders.SendInvoice(ctx, actor, in.ID, orders.OperationInput(in.Body), identity.Permit(ctx, "customers.read") == nil, h.mail)
		if err != nil {
			return nil, mapError(err)
		}
		return &operationOutput{Body: platformhttp.Data(OrderOperationOutcome(out))}, nil
	})
	for _, route := range []struct{ action, suffix, id string }{{"return-receive", "receive", "receiveOrderReturn"}, {"return-exchange", "exchange", "exchangeOrderReturn"}, {"return-close", "close", "closeOrderReturn"}} {
		huma.Register(api, huma.Operation{OperationID: route.id, Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/returns/{return_id}/" + route.suffix, Summary: route.id, Tags: []string{"orders"}, Errors: []int{401, 403, 404, 409, 422, 503, 504}}, func(ctx context.Context, in *returnOperationInput) (*operationOutput, error) {
			return h.operate(ctx, in.ID, route.action, in.ReturnID, in.Body)
		})
	}
}
func (h *Handler) operate(ctx context.Context, id int64, action, returnID string, in OrderOperationInput) (*operationOutput, error) {
	actor, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.orders.Operate(ctx, actor, id, action, returnID, orders.OperationInput(in))
	if err != nil {
		return nil, mapError(err)
	}
	return &operationOutput{Body: platformhttp.Data(OrderOperationOutcome(out))}, nil
}
