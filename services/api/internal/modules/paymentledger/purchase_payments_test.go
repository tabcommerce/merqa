package paymentledger

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
)

func TestPurchasePaymentBindsCheckout(t *testing.T) {
	p := ledgerdb.PurchasePaymentRow{ContractID: uuid.New(), Cycle: 1, OrderID: pgtype.Int8{Int64: 42, Valid: true}, Currency: "USD", ProductID: 12, Quantity: 3, Quote: []byte(`{"unit":130,"shipping":10,"tax":0,"currency":"USD","total":400}`)}
	a := CheckoutIntent{Checkout: uuid.NewString(), Provider: "stripe", Mode: "test", Attempt: 1, Revision: 1, Inventory: json.RawMessage(`{"Order":42}`)}
	f := FrozenCheckout{Minor: 400, Quote: checkoutwire.PrepareQuote{Currency: "USD", Items: []checkoutwire.PrepareItem{{Product: 12, Quantity: 3}}}}
	if !matchesPurchase(p, a, f, nil) {
		t.Fatal("first purchase rejected")
	}
	for _, change := range []func(*CheckoutIntent){func(a *CheckoutIntent) { a.Provider = "paypal" }, func(a *CheckoutIntent) { a.Mode = "live" }, func(a *CheckoutIntent) { a.Attempt++ }, func(a *CheckoutIntent) { a.Inventory = []byte(`{"Order":43}`) }} {
		b := a
		change(&b)
		if matchesPurchase(p, b, f, nil) {
			t.Fatal("wrong tender, order or retry accepted")
		}
	}
	p.Cycle = 2
	if matchesPurchase(p, a, f, nil) {
		t.Fatal("browser initiated a renewal")
	}
}
func TestPurchaseSettlementRequiresStockAndBinding(t *testing.T) {
	a := ledger.Axes{Funds: ledger.Captured, Stock: ledger.Reserved, Woo: ledger.Pending}
	if out := purchaseOutcome(a, true, false); out.Status == "paid" {
		t.Fatal("capture alone activated contract")
	}
	a.Woo, a.Stock, a.Eligibility = ledger.Paid, ledger.Deducted, ledger.Eligible
	if out := purchaseOutcome(a, false, false); out.Status != "paid" || out.Reason == "" {
		t.Fatal("missing consent binding activated contract")
	}
	if out := purchaseOutcome(a, true, false); out.Status != "paid" || out.Reason != "" {
		t.Fatal("eligible order did not activate")
	}
	if out := purchaseOutcome(ledger.Axes{Funds: ledger.Unpaid}, true, true); out.Status != "processing" || out.Outcome != "unknown" {
		t.Fatal("uncertain payment was lost")
	}
}

func TestPurchaseRetryBindsDeclineCustomerAndQuote(t *testing.T) {
	p := ledgerdb.PurchasePaymentRow{ContractID: uuid.New(), Cycle: 1, CustomerID: 88, OwnerVersion: 3, AuthorizationVersion: 1, CurrentAuthorization: 1, OwnerStatus: "paused", OwnerBlock: "payment_declined", Status: "failed", BlockReason: "payment_declined", DeclinedRef: "pi_old", CustomerRef: "cus_A", Mode: "test", Merchant: "acct_A", Generation: 1, Source: "native", AdmittedAt: pgtype.Timestamptz{Valid: true}, Quote: []byte(`{"total":799,"unit":799,"tax":0,"shipping":0,"currency":"USD"}`)}
	r := ledger.PurchaseRetry{Contract: p.ContractID, Cycle: 1, CustomerID: 88, Version: 3, Quote: ledger.RenewalQuote{Total: 799, Unit: 799, Currency: "USD"}}
	if !validPurchaseRetry(p, &r) {
		t.Fatal("eligible retry rejected")
	}
	for _, change := range []func(*ledgerdb.PurchasePaymentRow){
		func(p *ledgerdb.PurchasePaymentRow) { p.OwnerStatus = "cancelled" },
		func(p *ledgerdb.PurchasePaymentRow) { p.Status = "processing" },
		func(p *ledgerdb.PurchasePaymentRow) { p.BlockReason = "payment_unknown" },
		func(p *ledgerdb.PurchasePaymentRow) { p.OwnerVersion++ },
		func(p *ledgerdb.PurchasePaymentRow) { p.CustomerID++ },
		func(p *ledgerdb.PurchasePaymentRow) { p.CurrentAuthorization++ },
		func(p *ledgerdb.PurchasePaymentRow) { p.DeclinedRef = "" },
		func(p *ledgerdb.PurchasePaymentRow) {
			p.Quote = []byte(`{"total":799,"unit":700,"shipping":99,"currency":"USD"}`)
		},
	} {
		q := p
		change(&q)
		if validPurchaseRetry(q, &r) {
			t.Fatal("unsafe second attempt")
		}
	}
	if validPurchaseRetry(p, nil) {
		t.Fatal("ordinary checkout retried a purchase")
	}
}
