package cart

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/orders"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestCompanyDepositPayLink(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	v := s.visit("")
	v.Customer = "ada"
	buyer := Customer{ID: s.customer}
	const key = "company-deposit-order"
	s.Exec(`INSERT INTO commerce.orders(id,order_key,customer_id,order_state,funds_state,payment_method,currency,total_amount,business_purchase)
VALUES (42,$1,$2,'pending','unpaid','company_terms','USD',100,
'{"location_id":"91","terms":30,"deposit_percent":25,"deposit_amount":"25.00","balance_amount":"75.00"}')`, key, s.customer)

	check := func(state, payment string) {
		t.Helper()
		page, err := s.svc.OrderPay(ctx, s.ID, buyer, markets.Selection{}, 0, key, "")
		if err != nil || page.State != state || len(page.PaymentMethods) != 0 {
			t.Fatalf("pay link: %+v %v, want %s without payment methods", page, err, state)
		}
		status, err := s.svc.PayStatus(ctx, v, 0, key, "")
		if err != nil || status.State != state || status.Order == nil || status.Order.NeedsPayment {
			t.Fatalf("payment poll: %+v %v, want %s", status, err, state)
		}
		result, err := s.svc.CompleteOrderPayment(ctx, v, 0, key)
		if err != nil || result.Payment.Status != payment {
			t.Fatalf("payment completion: %+v %v, want %s", result, err, payment)
		}
		if _, _, err := s.svc.PayOrder(ctx, v, 0, key, "", "cod", nil); !errors.Is(err, errNotPayable) {
			t.Fatalf("full payment via old link: %v", err)
		}
	}

	check("awaiting_payment", "awaiting_payment")
	// Even a stale provider method on the cart must not start a new attempt.
	checkout := uuid.New()
	s.Exec(`UPDATE commerce.orders SET checkout_id=$1,payment_method='merqa_stripe' WHERE id=42`, checkout)
	placed, err := sqlc.New(s.DB).CheckoutPayable(ctx, checkout)
	if err != nil || waiting(placed) {
		t.Fatalf("deposit order available to provider: %v", err)
	}
	s.Exec(`UPDATE commerce.orders SET business_purchase=jsonb_set(business_purchase,'{deposit_received}','true'),payment_method='company_terms',order_state='processing' WHERE id=42`)
	check("awaiting_payment", "awaiting_payment")
	if err := s.svc.CancelOrder(ctx, s.ID, s.customer, 42); !errors.Is(err, orders.ErrNotCancellable) {
		t.Fatalf("cancel with a held deposit: %v", err)
	}
	s.Exec(`UPDATE commerce.orders SET funds_state='paid',paid_at=now() WHERE id=42`)
	check("paid", "success")
}
