package cart

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/domain/commerce/replenishment"
	ledger "tabcommerce.io/domain/payments"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

func TestPurchaseRetryRequiresFinalDecline(t *testing.T) {
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	checkout, store := uuid.New(), uuid.New()
	in := PurchaseRetry{OrderNumber: "MQ-1001", Version: 2, PaymentMethod: "pm_new", ConfirmPayment: true, AcceptRecurring: true, ExpectedTotal: 1400, Currency: "USD"}
	amounts := replenishment.Quote{Unit: 900, Shipping: 500, Total: 1400, Currency: "USD"}
	g := sessionGrant{Source: "native", Merchant: "acct_test", Mode: "test", Generation: 2, Provider: "stripe"}
	row := sqlc.CheckoutPayableRow{ID: 7, Number: in.OrderNumber, OrderState: "failed", FundsState: "unpaid", PaymentMethod: "merqa_stripe", Currency: "USD", PriceDecimals: 2, TotalAmount: "14.00", ReadAt: pgtype.Timestamptz{Time: now, Valid: true}, BillingAddress: []byte(`{"country":"US"}`), Lines: []byte(`[{"product_id":12,"quantity":1,"total":"9.00"}]`), Shipping: []byte(`[{"rate_id":"merqa_shipping:1","total":"5.00"}]`)}
	first, err := newIntent(store, checkout, row, g, 1, "merqa_stripe", ledger.CheckoutTenderDigest("pm_original"))
	if err != nil {
		t.Fatal(err)
	}
	original := sessionOriginal{sessionGrant: g, Attempt: 1, Revision: 1, Order: 7, Funds: ledger.Failed, Retryable: true, AbandonAt: first.AbandonAt}
	if err := json.Unmarshal(first.Quote, &original.frozen); err != nil {
		t.Fatal(err)
	}
	build := func(p payable, req PurchaseRetry, at time.Time) (ledger.CheckoutIntent, error) {
		return purchaseRetryIntent(store, checkout, p, req, amounts, at)
	}
	fixture := func() payable {
		grant, attempt := g, original
		return payable{order: row, session: sessionPayment{Grant: &grant, Original: &attempt}}
	}
	if !canRetryPurchase(fixture(), in.OrderNumber, now) || canRetryPurchase(fixture(), in.OrderNumber, now.Add(quoteLifetime)) {
		t.Fatal("account retry must close when the original quote expires")
	}
	next, err := build(fixture(), in, now.Add(time.Minute))
	if err != nil || next.Attempt != 2 || next.Checkout != first.Checkout || next.Prepare == first.Prepare || next.AbandonAt != first.AbandonAt {
		t.Fatalf("new attempt: %v", err)
	}
	var frozen ledger.FrozenCheckout
	if json.Unmarshal(next.Quote, &frozen) != nil || !frozen.Expires.Equal(original.frozen.Expires) || !frozen.Issued.Equal(original.frozen.Issued) || frozen.TenderDigest != ledger.CheckoutTenderDigest(in.PaymentMethod) {
		t.Fatal("new attempt changed the quote window or tender")
	}
	for name, change := range map[string]func(*payable, *PurchaseRetry){
		"no confirmation":   func(_ *payable, r *PurchaseRetry) { r.ConfirmPayment = false },
		"no future consent": func(_ *payable, r *PurchaseRetry) { r.AcceptRecurring = false },
		"same tender":       func(_ *payable, r *PurchaseRetry) { r.PaymentMethod = "pm_original" },
		"other order":       func(_ *payable, r *PurchaseRetry) { r.OrderNumber = "1002" },
		"other total":       func(_ *payable, r *PurchaseRetry) { r.ExpectedTotal++ },
		"no prior attempt":  func(p *payable, _ *PurchaseRetry) { p.session.Original = nil },
		"unknown":           func(p *payable, _ *PurchaseRetry) { p.session.Original.Funds = ledger.Processing },
		"not released":      func(p *payable, _ *PurchaseRetry) { p.session.Original.Retryable = false },
		"closed":            func(p *payable, _ *PurchaseRetry) { p.order.OrderState = "cancelled" },
		"paid":              func(p *payable, _ *PurchaseRetry) { p.order.FundsState = "paid" },
		"changed account":   func(p *payable, _ *PurchaseRetry) { p.session.Grant.Merchant = "another" },
		"new grant":         func(p *payable, _ *PurchaseRetry) { p.session.Grant.Generation++ },
		"repeated retry":    func(p *payable, _ *PurchaseRetry) { p.session.Original.Attempt = 2 },
		"changed order":     func(p *payable, _ *PurchaseRetry) { p.order.BillingAddress = []byte(`{"country":"GB"}`) },
	} {
		p, r := fixture(), in
		change(&p, &r)
		if _, err := build(p, r, now); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if _, err := build(fixture(), in, original.frozen.Expires); err == nil {
		t.Fatal("expired payment was revived")
	}
}
