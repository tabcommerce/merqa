package paymentledger_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/api/testdata/checkoutgrant"
	"tabcommerce.io/api/testdata/nativeorder"

	"github.com/google/uuid"
	routes "tabcommerce.io/api/internal/http/routes/paymentledger"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	domain "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
)

type checkoutProvider struct {
	t                 *testing.T
	ref               string
	creates, confirms int
	state             provider.State
	method            string
	reconfirms        int
}

func (p *checkoutProvider) Create(_ context.Context, a provider.Attempt, command string) (string, error) {
	if command == "" || a.Amount.Minor != 799 {
		p.t.Error("unbound create")
	}
	p.creates++
	return p.ref, nil
}
func (p *checkoutProvider) Confirm(_ context.Context, _ provider.Attempt, ref, command, method string) error {
	if ref != p.ref || command == "" || method != "pm_test" {
		p.t.Error("unbound confirmation")
	}
	p.confirms++
	return nil
}
func (p *checkoutProvider) AttachedMethod(_ context.Context, _ provider.Attempt, _ string) (string, provider.State, error) {
	return p.method, p.state, nil
}
func (p *checkoutProvider) Challenge(_ context.Context, _ provider.Attempt, ref, original string) (string, error) {
	if ref != p.ref || original != "pm_test" {
		return "", provider.ErrMismatch
	}
	return ref + "_secret_transient", nil
}
func (p *checkoutProvider) Reconfirm(_ context.Context, _ provider.Attempt, ref, id, original string) error {
	if ref != p.ref || id == "" || original != "pm_test" || p.state != provider.AwaitingConfirmation {
		return provider.ErrInvalid
	}
	p.reconfirms++
	p.state = provider.Captured
	return provider.ErrUnknown
}
func (p *checkoutProvider) Cancel(context.Context, provider.Attempt, string, string) error {
	return provider.ErrInvalid
}
func (p *checkoutProvider) Recover(context.Context, provider.Attempt) (provider.Observation, error) {
	return provider.Observation{}, provider.ErrInvalid
}
func (p *checkoutProvider) Lookup(_ context.Context, a provider.Attempt, ref string) (provider.Observation, error) {
	if ref != p.ref || p.confirms != 1 {
		return provider.Observation{}, provider.ErrMismatch
	}
	return provider.Observation{Reference: ref, State: p.state, Amount: a.Amount}, nil
}

func TestSignedCheckoutResumesOriginalNativeWriteAndSettlesOnce(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	gateway := &checkoutProvider{t: t, ref: "pi_" + uuid.NewString()}
	now := time.Now().UTC().Truncate(time.Second)
	expiry := now.Add(10 * time.Minute)
	checkout, order := nativeorder.Place(t, db, store, "USD", "7.99")
	// The native order and its stock are written by Jobs. This stand-in keeps one
	// witness per command, loses the reply to the first write, and answers a
	// read-only lookup of that command with the witness it kept.
	records := map[string]checkoutwire.CheckoutWitness{}
	mutations := 0
	driver := ledger.CheckoutDriver{DB: db, Native: func(_ context.Context, j ledger.CheckoutDispatch) (ledger.CheckoutObservation, error) {
		c, err := ledger.NativeCheckoutCommand(j)
		if err != nil {
			return ledger.CheckoutObservation{}, err
		}
		if c.Store != store.String() || c.Checkout != checkout || c.Revision != 1 || c.Attempt != 1 {
			t.Errorf("native command for another attempt: %+v", c)
		}
		if c.ReadOnly {
			w, ok := records[c.Command]
			if !ok {
				return ledger.CheckoutObservation{}, ledger.ErrCheckoutConflict
			}
			return ledger.NativeCheckoutObservation(w)
		}
		mutations++
		switch c.Operation {
		case "prepare":
			records[c.Command] = checkoutwire.CheckoutWitness{Command: c.Command, Order: order, Version: 1, Stock: "reserved", Projection: "pending", OriginalLines: checkoutwire.CheckoutLineIDs{Items: []int64{7201}}, Until: expiry}
			return ledger.CheckoutObservation{}, errors.New("native reply lost")
		case "settle_paid":
			if c.Order != order || c.Version != 1 || c.Reference != gateway.ref {
				t.Error("wrong native settlement")
			}
			w := checkoutwire.CheckoutWitness{Command: c.Command, Order: order, Version: 2, Stock: "deducted", Projection: "paid", Paid: true}
			records[c.Command] = w
			return ledger.NativeCheckoutObservation(w)
		}
		t.Errorf("unexpected native operation %s", c.Operation)
		return ledger.CheckoutObservation{}, ledger.ErrCheckoutConflict
	}}
	handler := routes.CheckoutHandler{Driver: driver, Storefront: public, ProviderWithMethod: func(method string) ledger.CheckoutAuthority {
		return ledger.CheckoutProviderAuthority(func(_ context.Context, m provider.Merchant) (ledger.CheckoutProvider, error) {
			if m.Store != store.String() || m.Account != "acct_one" {
				return nil, provider.ErrUnauthorized
			}
			return gateway, nil
		}, method)
	}}
	mux := http.NewServeMux()
	mux.Handle("POST "+domain.CheckoutPath, handler)
	payments := httptest.NewServer(mux)
	defer payments.Close()
	address := strings.TrimPrefix(payments.URL, "http://")
	client, err := domain.NewCheckoutClient(address, private)
	if err != nil {
		t.Fatal(err)
	}
	a := domain.CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 4, Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "acct_one", ConnectionGeneration: 3}
	checkoutgrant.Select(t, db, &a)
	a.Inventory, _ = json.Marshal(map[string]int64{"Order": order})
	a.Quote, _ = json.Marshal(domain.FrozenCheckout{Quote: checkoutwire.PrepareQuote{Currency: "USD", PaymentMethod: "merqa_stripe", Billing: map[string]string{"email": "buyer@example.test"}, Totals: map[string]string{"total": "7.99"}, Items: []checkoutwire.PrepareItem{{Product: 77, Quantity: 2, Total: "7.00", Taxes: []checkoutwire.PrepareAmount{{Rate: 9, Amount: "0.99"}}}}}, Minor: 799, Scale: 2, Fingerprint: strings.Repeat("a", 64), TenderDigest: domain.CheckoutTenderDigest("pm_test"), Issued: now, Expires: expiry})
	ctx, _ := domain.WithCheckoutShopper(t.Context(), []byte("trusted fixture"), store, "198.51.100.23", "none")
	_, foreign, _ := ed25519.GenerateKey(nil)
	wrong, _ := domain.NewCheckoutClient(address, foreign)
	if _, err := wrong.Submit(ctx, a, "pm_test"); err == nil {
		t.Fatal("foreign signer accepted")
	}
	blank := a
	var blankQuote domain.FrozenCheckout
	if err := json.Unmarshal(a.Quote, &blankQuote); err != nil {
		t.Fatal(err)
	}
	blankQuote.TenderDigest = domain.CheckoutTenderDigest("")
	blank.Quote, _ = json.Marshal(blankQuote)
	if _, err := client.Submit(ctx, blank, ""); err == nil || mutations != 0 || gateway.creates != 0 {
		t.Fatal("missing card method reached native or provider dispatch")
	}
	if _, err := client.Submit(ctx, a, "pm_other"); err == nil || mutations != 0 {
		t.Fatal("tender substitution accepted")
	}
	if _, err := client.Submit(ctx, a, "pm_test"); err == nil || mutations != 1 || gateway.creates != 0 {
		t.Fatal("lost native receipt accepted", err, mutations)
	}
	// Both the initial charge and a later reconfirm require admission. The
	// source includes trusted ingress information and the attack signal is durable.
	attack := func(op string) {
		t.Helper()
		if _, err := db.Exec(ctx, `UPDATE commerce.checkout_commands SET admission_at=now()-interval '3 minutes',admission_mode='test',admission_source=sha256('other'),store_attack_until=now()+interval '30 minutes' WHERE operation=$1`, op); err != nil {
			t.Fatal(err)
		}
	}
	attack("prepare")
	if _, err := client.Submit(ctx, a, "pm_test"); !errors.Is(err, domain.ErrPaymentChallenge) || gateway.creates != 0 {
		t.Fatal("unverified initial charge", err, gateway.creates)
	}
	verified, _ := domain.WithCheckoutShopper(ctx, []byte("trusted fixture"), store, "198.51.100.23", "verified")
	gateway.state = provider.RequiresAction
	gateway.method = "pm_test"
	result, err := client.Submit(verified, a, "pm_test")
	if err != nil || result.Action == nil || result.Action.Type != "confirm" || result.Action.Data["client_secret"] != gateway.ref+"_secret_transient" {
		t.Fatal("missing private challenge", err)
	}
	gateway.method = "pm_replaced"
	gateway.state = provider.AwaitingConfirmation
	if _, err := client.Continue(ctx, a); err == nil || gateway.reconfirms != 0 {
		t.Fatal("foreign attached method authorized")
	}
	gateway.method = "pm_test"
	if _, err := client.Continue(ctx, a); !errors.Is(err, domain.ErrPaymentChallenge) || gateway.reconfirms != 0 {
		t.Fatal("unverified original return reconfirmed", err, gateway.reconfirms)
	}
	if _, err := client.Continue(verified, a); err == nil || gateway.reconfirms != 1 {
		t.Fatal("lost reconfirm was classified as complete", err, gateway.reconfirms)
	}
	result, err = client.Continue(ctx, a)
	if err != nil || result.Axes.Eligibility != domain.Eligible || result.Action != nil || gateway.reconfirms != 1 {
		t.Fatal("failed to recover original SCA", result, err)
	}
	var leaked bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.checkout_commands c WHERE (to_jsonb(c)::text LIKE '%secret_transient%' OR to_jsonb(c)::text LIKE '%pm_test%'))`).Scan(&leaked); err != nil || leaked {
		t.Fatal("private tender in command journal", err)
	}
	for range 2 {
		result, err := client.Submit(ctx, a, "pm_test")
		if err != nil || result.Order != order || result.Axes.Eligibility != domain.Eligible {
			t.Fatal(result, err)
		}
	}
	if mutations != 2 || gateway.creates != 1 || gateway.confirms != 1 {
		t.Fatal("duplicate external write")
	}
	var receipt uuid.UUID
	if err := db.QueryRow(ctx, "SELECT id FROM commerce.payment_captures WHERE checkout_id=$1", a.Checkout).Scan(&receipt); err != nil {
		t.Fatal(err)
	}
	lease := uuid.New()
	if _, err := db.Exec(ctx, "UPDATE commerce.checkout_attempts SET completion_claim=$1,completion_due=now()+interval '10 minutes'", lease); err != nil {
		t.Fatal(err)
	}
	var proof []byte
	if err := db.QueryRow(ctx, "SELECT commerce.checkout_fulfillment_source($1)", lease).Scan(&proof); err != nil {
		t.Fatal(err)
	}
	var capture struct {
		Order, Captured   int64
		Checkout, Payment string
	}
	if err := json.Unmarshal(proof, &capture); err != nil {
		t.Fatalf("fulfillment snapshot: %v", err)
	}
	if capture.Order != order || capture.Checkout != checkout || capture.Captured != 799 || capture.Payment != gateway.ref {
		t.Fatalf("fulfillment snapshot names another capture: %+v", capture)
	}
	completed := time.Now().UTC().Truncate(time.Microsecond)
	post := func(claim uuid.UUID, want bool) {
		t.Helper()
		var wrote bool
		if err := db.QueryRow(ctx, "SELECT commerce.record_checkout_fulfillment($1,$2,$3)", claim, proof, completed).Scan(&wrote); err != nil || wrote != want {
			t.Fatalf("native completion wrote %v: %v", wrote, err)
		}
	}
	post(uuid.New(), false)
	post(lease, false)
	if _, err := db.Exec(ctx, `UPDATE commerce.orders SET order_state='completed', funds_state='paid', provider_reference=$2, completed_at=$3 WHERE id=$1`, order, gateway.ref, completed); err != nil {
		t.Fatal(err)
	}
	// Completing the order consumed a fresh claim in the same transaction.
	post(lease, false)
	var completedCount int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.payment_outbox WHERE topic='order.fulfilled' AND business_key=$1", "checkout:"+a.Prepare.String()).Scan(&completedCount); err != nil || completedCount != 1 {
		t.Fatal("unexpected completion facts", completedCount, err)
	}
	claim := ledger.RefundRequest{Store: store, Actor: uuid.New(), Receipt: receipt, Command: uuid.New(), Currency: "USD", Lines: map[string]ledger.Allocation{"7201": {Quantity: 1, Net: 350, Taxes: map[int64]int64{9: 49}}}}
	balance, err := ledger.ClaimRefund(ctx, db, claim)
	if err != nil || balance.Amount != 399 {
		t.Fatal("original line allocation unavailable", balance, err)
	}

}
