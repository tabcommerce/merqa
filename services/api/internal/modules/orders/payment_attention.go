package orders

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

var (
	// ErrPaymentAttentionInvalid: an attention ID is 12 lowercase hex characters (payment-attention.md).
	ErrPaymentAttentionInvalid = errors.New("invalid payment situation")
	// ErrPaymentAttentionNotFound: no such order, or no such situation on it.
	ErrPaymentAttentionNotFound = errors.New("payment situation not found")
	// ErrPaymentAttentionConflict: an open dispute, which the payment provider decides.
	ErrPaymentAttentionConflict = errors.New("payment situation cannot be marked handled now")
)

var attentionID = regexp.MustCompile(`^[a-f0-9]{12}$`)

// PaymentAttention is one open payment situation on an order: what the merchant must decide
// (payment-attention.md). Codes are closed; the Admin words them. The store raises dispute_open
// when the payment ledger holds an order's fulfilment for a dispute.
type PaymentAttention struct {
	ID               string `json:"id" pattern:"^[a-f0-9]{12}$"`
	Code             string `json:"code" enum:"duplicate_payment,replaced_attempt_paid,closed_order_paid,paid_without_stock,unpaid_hold_lost,amount_mismatch,refund_pending,refund_failed,refund_uncertain,refund_reversed,provider_paid_after_manual,dispute_open,dispute_lost,payment_unresolved,pickup_point_dropped"`
	RaisedAt         string `json:"raised_at" doc:"UTC"`
	CanDismiss       bool   `json:"can_dismiss" doc:"The merchant may mark it handled; false for an open dispute, which the payment provider decides"`
	BankPending      bool   `json:"bank_pending,omitempty" doc:"payment_unresolved: a bank payment may still be on its way"`
	CanRetry         bool   `json:"can_retry,omitempty" doc:"refund_failed: the refusal can be retried later (a limit, a payment not yet confirmed)"`
	RefundProcessing bool   `json:"refund_processing,omitempty" doc:"refund_pending: the provider accepted the refund and is still processing it; Merqa keeps checking and Mark as handled does not free refunds"`
	RaisedStatus     string `json:"raised_status,omitempty" doc:"closed_order_paid: the order's status when it was raised (cancelled, failed or refunded)"`
	Provider         string `json:"provider" doc:"stripe, paypal, mollie, test; empty when unknown"`
	Payment          string `json:"payment" doc:"The provider payment to look at (Stripe/Mollie payment, PayPal capture); empty when unknown"`
	PaymentURL       string `json:"payment_url" doc:"The provider's page for that payment (Stripe or PayPal only); empty when there is none"`
	RefundID         int64  `json:"refund_id" doc:"The order refund it is about; 0 when none"`
	Amount           string `json:"amount" doc:"Decimal; empty when unknown"`
	Currency         string `json:"currency"`
}

// HandlePaymentAttention marks one open situation handled. The only situation the store raises is an
// open dispute, which closes when the payment provider decides it, so the merchant cannot dismiss it.
func (s *Service) HandlePaymentAttention(ctx context.Context, actor audit.Actor, id int64, attentionID_ string) (Order, error) {
	if id < 1 || !attentionID.MatchString(attentionID_) {
		return Order{}, ErrPaymentAttentionInvalid
	}
	o, err := load(ctx, sqlc.New(s.deps.DB), actor.StoreID, id)
	switch {
	case errors.Is(err, ErrNotFound):
		err = ErrPaymentAttentionNotFound
	case err == nil:
		err = ErrPaymentAttentionNotFound
		for _, open := range attention(o.FulfillmentHolds, o.ID, o.ProviderReference, o.Currency, o.UpdatedAt) {
			if open.ID == attentionID_ {
				err = ErrPaymentAttentionConflict
			}
		}
	}
	s.audit(ctx, actor, audit.Write{Action: "order.payment_attention_handle", ResourceType: "order", ResourceID: ref(id), Request: map[string]any{"attention_id": attentionID_}}, err)
	return Order{}, err
}

var paymentRef = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)

// Use the mode recorded at capture, even if the store has since switched accounts.
func disputePaymentURL(provider, mode, payment string) string {
	if !paymentRef.MatchString(payment) {
		return ""
	}
	switch provider {
	case "stripe":
		if !strings.HasPrefix(payment, "pi_") || len(payment) == 3 {
			return ""
		}
		switch mode {
		case "live":
			return "https://dashboard.stripe.com/payments/" + payment
		case "test":
			return "https://dashboard.stripe.com/test/payments/" + payment
		}
	case "paypal":
		switch mode {
		case "live":
			return "https://www.paypal.com/activity/payment/" + payment
		case "test", "sandbox":
			return "https://www.sandbox.paypal.com/activity/payment/" + payment
		}
	}
	return ""
}
