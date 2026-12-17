package cart

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/replenishment"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

type PurchaseRetry struct {
	OrderNumber     string `json:"order_number" pattern:"^[A-Za-z0-9-]{1,40}$"`
	Version         int64  `json:"version" minimum:"1"`
	PaymentMethod   string `json:"payment_method" maxLength:"200"`
	ExpectedTotal   int64  `json:"expected_total" minimum:"1"`
	Currency        string `json:"currency" pattern:"^[A-Z]{3}$"`
	ConfirmPayment  bool   `json:"confirm_payment"`
	AcceptRecurring bool   `json:"accept_recurring"`
}

func (r PurchaseRetry) confirmed() bool {
	return r.AcceptRecurring && r.ConfirmPayment && r.Version > 0 && r.ExpectedTotal > 0 && r.OrderNumber != "" && len(r.PaymentMethod) <= 200 && purchaseCard.MatchString(r.PaymentMethod)
}

// Retryable comes from the native ledger. It requires the prior decline,
// released inventory and a failed order projection. Never extend either
// deadline or reuse a previous tender on a shopper-initiated retry.
func canRetryPurchase(p payable, number string, now time.Time) bool {
	o, g := p.session.Original, p.session.Grant
	if o == nil || g == nil || o.sessionGrant != *g || o.Provider != "stripe" || o.Mode != "test" || o.Attempt != 1 || o.Revision != 1 || !o.Retryable || o.Funds != ledger.Failed {
		return false
	}
	if p.order.OrderState != "failed" || p.order.FundsState != "unpaid" || p.order.PaymentMethod != "merqa_stripe" || p.order.ID != o.Order || p.order.Number != number {
		return false
	}
	prior := o.frozen
	if prior.Issued.IsZero() || now.Before(prior.Issued) || !now.Before(prior.Expires) || prior.Expires.After(prior.Issued.Add(quoteLifetime)) || !now.Before(o.AbandonAt) {
		return false
	}
	return true
}

func purchaseRetryIntent(store, checkout uuid.UUID, p payable, in PurchaseRetry, amounts replenishment.Quote, now time.Time) (ledger.CheckoutIntent, error) {
	var empty ledger.CheckoutIntent
	o, g := p.session.Original, p.session.Grant
	if !in.confirmed() || in.Currency != amounts.Currency || in.ExpectedTotal != amounts.Total {
		return empty, errPurchaseInvalid
	}
	if !canRetryPurchase(p, in.OrderNumber, now) {
		return empty, errNotPayable
	}
	prior := o.frozen
	tender := ledger.CheckoutTenderDigest(in.PaymentMethod)
	if prior.TenderDigest == "" || prior.TenderDigest == tender || prior.Minor != amounts.Total || prior.Quote.Currency != amounts.Currency {
		return empty, errNotPayable
	}
	next, err := newIntent(store, checkout, p.order, *g, 2, p.order.PaymentMethod, tender)
	if err != nil {
		return empty, err
	}
	var frozen ledger.FrozenCheckout
	if json.Unmarshal(next.Quote, &frozen) != nil || frozen.Scale != prior.Scale || frozen.Minor != prior.Minor || !reflect.DeepEqual(frozen.Quote, prior.Quote) {
		return empty, errPurchaseChanged
	}
	frozen.Issued, frozen.Expires = prior.Issued, prior.Expires
	next.AbandonAt = o.AbandonAt
	next.Quote, err = json.Marshal(frozen)
	return next, err
}

// RetryPurchase revalidates ownership, original order, price, address and
// stock. Payments serializes final admission after this transaction commits.
func (s *Service) RetryPurchase(ctx context.Context, request Visit, id uuid.UUID, in PurchaseRetry) (*storeapi.Result, error) {
	v, err := s.purchaseVisit(ctx, request)
	if err != nil {
		return nil, err
	}
	if !in.confirmed() {
		return nil, errPurchaseInvalid
	}
	if s.deps.Payments == nil {
		return nil, errPayUnavailable
	}
	var checkout uuid.UUID
	var intent ledger.CheckoutIntent
	var retry ledger.PurchaseRetry
	err = pgx.BeginFunc(ctx, s.deps.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockCustomerPurchase(ctx, sqlc.LockCustomerPurchaseParams{ID: id, CustomerID: v.customer.ID, Version: in.Version}); err != nil {
			return err
		}
		failed, err := q.DeclinedPurchaseOrder(ctx, sqlc.DeclinedPurchaseOrderParams{ID: id, CustomerID: v.customer.ID, Version: in.Version, OrderNumber: in.OrderNumber})
		if err != nil {
			return err
		}
		r, err := q.PurchaseContext(ctx, id)
		if err != nil {
			return err
		}
		if r.StoreID != v.store || r.Email != v.customer.Email || failed.Cycle > 1 && !r.FirstPaid {
			return errNotPayable
		}
		checkout = failed.Checkout
		_, qt, err := contractPrice(ctx, q, r, checkout, true)
		if errors.Is(err, replenishment.ErrStock) {
			return errOutOfStock
		}
		if errors.Is(err, replenishment.ErrUnavailable) {
			return errPurchaseUnavailable
		}
		if err != nil {
			return err
		}
		a := purchaseAmounts(qt)
		var original replenishment.Quote
		if json.Unmarshal(failed.Quote, &original) != nil || original != a || requiresPurchaseConsent(a, r.CommerceRecurringAuthorization, nil) {
			return errPurchaseChanged
		}
		p, err := readPayment(ctx, q, checkout, "stripe")
		if err != nil {
			return err
		}
		intent, err = purchaseRetryIntent(v.store, checkout, p, in, a, p.order.ReadAt.Time)
		if err != nil {
			return err
		}
		retry = ledger.PurchaseRetry{Contract: id, CustomerID: v.customer.ID, Version: in.Version, Cycle: failed.Cycle, Quote: ledger.RenewalQuote{Unit: a.Unit, Tax: a.Tax, Shipping: a.Shipping, Total: a.Total, Currency: a.Currency}}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotPayable
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkoutDeadline)
	defer cancel()
	ctx, err = s.deps.Payments.WithShopper(ctx, v.store, v.Shopper.IP, v.Shopper.Challenge)
	if err != nil {
		return nil, errPayUnavailable
	}
	answer, err := s.deps.Payments.RetryPurchase(ctx, intent, in.PaymentMethod, retry)
	if err != nil {
		return nil, paymentError(err)
	}
	return s.answered(ctx, v, checkout, answer)
}
