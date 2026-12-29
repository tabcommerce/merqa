package orders

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

type OrderEmailSender notifications.Sender
type OrderSentEmail orders.SentEmail
type OrderEmailResent orders.Resent
type OrderEmailResendInput orders.ResendInput

// OrderInvoicePreview is the invoice as it would be sent now.
type OrderInvoicePreview struct {
	Subject string `json:"subject"`
	HTML    string `json:"html"`
}
type OrderInvoicePreviewInput struct {
	CustomMessage string `json:"custom_message,omitempty" maxLength:"5000"`
}

type senderOutput struct {
	Body platformhttp.Envelope[OrderEmailSender]
}
type previewInput struct {
	ID   int64 `path:"order_id" minimum:"1"`
	Body OrderInvoicePreviewInput
}
type previewOutput struct {
	Body platformhttp.Envelope[OrderInvoicePreview]
}
type emailPath struct {
	ID     int64 `path:"order_id" minimum:"1"`
	NoteID int64 `path:"note_id" minimum:"1"`
}
type emailOutput struct {
	Body platformhttp.Envelope[OrderSentEmail]
}
type resendInput struct {
	ID     int64 `path:"order_id" minimum:"1"`
	NoteID int64 `path:"note_id" minimum:"1"`
	Body   OrderEmailResendInput
}
type resendOutput struct {
	Body platformhttp.Envelope[OrderEmailResent]
}

// sender is the store's readiness and the acting staff member; refused without a verified provider.
func (h *Handler) sender(ctx context.Context, actor audit.Actor) (notifications.Sender, error) {
	if h.mail == nil {
		return notifications.Sender{}, notifications.ErrNoProvider
	}
	sender, err := h.mail.Sender(ctx, actor.StoreID, actor.UserID)
	if err != nil {
		return notifications.Sender{}, err
	}
	if !sender.Ready {
		return notifications.Sender{}, notifications.ErrNoProvider
	}
	return sender, nil
}

// registerEmails: Send invoice's sender and preview, and the emails kept on an order
// (order-operations.md "Collecting payment", "Order emails in the timeline").
func (h *Handler) registerEmails(api huma.API) {
	errs := []int{401, 403, 404, 409, 422, 503, 504}
	huma.Register(api, huma.Operation{OperationID: "getOrderEmailSender", Method: http.MethodGet, Path: "/api/v1/orders/email-sender", Summary: "Whether the store can send order emails, its From and your email", Tags: []string{"orders"}, Errors: errs}, func(ctx context.Context, _ *struct{}) (*senderOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		if h.mail == nil {
			return &senderOutput{Body: platformhttp.Data(OrderEmailSender{})}, nil
		}
		out, err := h.mail.Sender(ctx, actor.StoreID, actor.UserID)
		if err != nil {
			return nil, mapError(err)
		}
		return &senderOutput{Body: platformhttp.Data(OrderEmailSender(out))}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "previewOrderInvoice", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/invoice/preview", Summary: "Render the invoice email for review; nothing is sent", Tags: []string{"orders"}, Errors: errs}, func(ctx context.Context, in *previewInput) (*previewOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		if _, err = h.sender(ctx, actor); err != nil {
			return nil, mapError(err)
		}
		out, err := h.orders.PreviewInvoice(ctx, actor.StoreID, in.ID, in.Body.CustomMessage, identity.Permit(ctx, "customers.read") == nil, h.mail)
		if err != nil {
			return nil, mapError(err)
		}
		return &previewOutput{Body: platformhttp.Data(OrderInvoicePreview{Subject: out.Subject, HTML: out.HTML})}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "getOrderEmail", Method: http.MethodGet, Path: "/api/v1/orders/{order_id}/emails/{note_id}", Summary: "The copy of an email kept on the order's timeline", Tags: []string{"orders"}, Errors: errs}, func(ctx context.Context, in *emailPath) (*emailOutput, error) {
		store, err := identity.Store(ctx)
		if err != nil {
			return nil, err
		}
		out, err := h.orders.Email(ctx, store, in.ID, in.NoteID)
		if err != nil {
			return nil, mapError(err)
		}
		if out.Template == "customer_invoice" {
			if err := identity.Permit(ctx, "orders.write"); err != nil {
				return nil, err
			}
		}
		return &emailOutput{Body: platformhttp.Data(OrderSentEmail(out))}, nil
	})
	huma.Register(api, huma.Operation{OperationID: "resendOrderEmail", Method: http.MethodPost, Path: "/api/v1/orders/{order_id}/emails/{note_id}/resend", Summary: "Resend a kept email to the customer or to yourself", Tags: []string{"orders"}, Errors: errs}, func(ctx context.Context, in *resendInput) (*resendOutput, error) {
		actor, err := identity.Actor(ctx)
		if err != nil {
			return nil, err
		}
		if err := identity.Permit(ctx, "orders.write"); err != nil {
			return nil, err
		}
		out, err := h.orders.ResendEmail(ctx, actor, in.ID, in.NoteID, orders.ResendInput(in.Body), h.mail)
		if err != nil {
			return nil, mapError(err)
		}
		return &resendOutput{Body: platformhttp.Data(OrderEmailResent(out))}, nil
	})
}
