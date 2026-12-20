package cart

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	paytest "tabcommerce.io/api/testdata/checkout"
	"tabcommerce.io/domain/commerce/nativesource"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/modules/account"
)

func TestReminderReturnsToOrdinaryCheckout(t *testing.T) {
	s := newShop(t)
	id := s.Product("Coffee", "coffee", "39.99")
	s.TrackProduct(id, 2)
	s.Exec("UPDATE commerce.customers SET accepts_marketing=true")
	// A reminder carries an item, never a previous quote or payment authority.
	s.Exec("UPDATE commerce.products SET regular_price=42 WHERE id=$1", id)
	_, token := s.add(t, "", id, 1)
	if total := s.addressed(t, token).Cart.Total; total != 4700 {
		t.Fatal("stale price on return", total)
	}
	v := s.visit(token)
	v.Customer = "ada"
	if _, err := s.submit(t, v, 4499, "cod"); refused(err) != "total_changed" {
		t.Fatal("accepted original price", err)
	}
	if _, err := s.submit(t, v, 4700, "cod"); err != nil {
		t.Fatal(err)
	}
	if s.Count("SELECT count(*) FROM commerce.orders") != 1 {
		t.Fatal("missing ordinary order")
	}
	for _, table := range []string{"purchase_contracts", "recurring_authorizations", "recurring_bindings", "purchase_attempts"} {
		if s.Count("SELECT count(*) FROM commerce."+table) != 0 {
			t.Fatal("reminder created", table)
		}
	}
}

func TestPurchaseVerifiedEmailAndReplay(t *testing.T) {
	testPurchaseEnrollment(t, false)
}

func TestPurchaseDeclineIdentifiesOnlyCommittedEnrollment(t *testing.T) {
	testPurchaseEnrollment(t, true)
}

func testPurchaseEnrollment(t *testing.T, decline bool) {
	t.Helper()
	ctx := t.Context()
	s := newWorkerShop(t, 0)
	s.Exec("UPDATE commerce.purchase_settings SET enrolling=true")
	var plan uuid.UUID
	if err := s.DB.QueryRow(ctx, "SELECT id FROM commerce.purchase_plans").Scan(&plan); err != nil {
		t.Fatal(err)
	}
	m := provider.Merchant{Store: s.ID.String(), Provider: "stripe", Mode: "test", Source: hex.EncodeToString(nativesource.OriginKey(s.ID)), Account: "acct_fixture", Generation: 2}
	peer := &renewalPeer{t: t, first: true, decline: decline}
	endpoint := httptest.NewServer(peer)
	defer endpoint.Close()
	gateway, err := paytest.ShopperStripe(ctx, m, workerTransport{strings.TrimPrefix(endpoint.URL, "http://"), func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	svc := s.processes(t, s.DB, m, gateway)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var code string
	auth := account.Native{DB: svc.deps.DB, Key: key, Deliver: func(_ context.Context, _ account.CustomerScope, _, _, sent string) error { code = sent; return nil }}
	svc.deps.Customer = func(ctx context.Context, store uuid.UUID, session string) (Customer, error) {
		who, err := auth.Customer(ctx, store, session)
		if errors.Is(err, account.ErrSignedOut) {
			return Customer{}, nil
		}
		if err != nil || who == nil {
			return Customer{}, err
		}
		return Customer{ID: who.ID, Email: who.Email}, nil
	}
	call, err := auth.For(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope := account.CustomerScope{Store: s.ID, Source: nativesource.ID(s.ID)}
	const email = "ada@example.test"
	v := s.visit("")
	v.Shopper.IP = "198.51.100.20"
	in := PurchaseInput{PlanID: plan, Quantity: 1, Timezone: "America/New_York", Address: map[string]string{"first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}}
	pay := PurchaseCheckout{PurchaseInput: in, ContactEmail: email, PaymentMethod: "pm_first", QuoteDigest: strings.Repeat("a", 64), IdempotencyKey: uuid.New(), AcceptRecurring: true}
	reject := func(stage string) {
		t.Helper()
		if _, err := svc.QuotePurchase(ctx, v, in); refused(err) != "sign_in_required" {
			t.Fatal(stage, err)
		}
		if _, err := svc.CheckoutPurchase(ctx, v, pay); refused(err) != "sign_in_required" {
			t.Fatal(stage, err)
		}
		s.expect(0, "purchase_contracts")
		s.expect(0, "orders")
	}
	reject("guest")
	if err = call.Request(ctx, scope, email, v.Shopper.IP); err != nil || code == "" {
		t.Fatal("challenge", err)
	}
	v.Customer = code
	reject("unexchanged code")
	v.Customer = ""
	s.Exec("UPDATE commerce.customers SET accepts_marketing=true")
	reject("marketing only")
	v.Customer, err = call.Exchange(ctx, scope, email, code, v.Shopper.IP)
	if err != nil {
		t.Fatal(err)
	}
	quote, err := svc.QuotePurchase(ctx, v, in)
	if err != nil {
		t.Fatal(err)
	}
	pay.QuoteDigest = quote.QuoteDigest
	pay.AcceptRecurring = false
	if _, err = svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("marketing is not consent", err)
	}
	pay.AcceptRecurring = true
	if decline {
		_, err = svc.CheckoutPurchase(ctx, v, pay)
		var failure *PurchaseDecline
		if !errors.Is(err, errPaymentFailed) || !errors.As(err, &failure) {
			t.Fatalf("expected declined enrollment: %v", err)
		}
		list, err := svc.Purchases(ctx, v)
		if err != nil || len(list.Contracts) != 1 || list.Contracts[0].ID != failure.ContractID || list.Contracts[0].FirstPaid {
			t.Fatalf("decline did not identify the shopper's unpaid contract: %+v %v", list, err)
		}
		s.expect(1, "orders")
		s.expect(0, "payment_captures")
		return
	}
	for range 2 {
		if _, err = svc.CheckoutPurchase(ctx, v, pay); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Purchases(ctx, v)
	if err != nil || len(list.Contracts) != 1 {
		t.Fatal("enrollment", err)
	}
	c := list.Contracts[0]
	if c.Status != "active" || !c.FirstPaid || c.Terms != "terms" || c.UnitCap != 900 || c.ShippingCap != 500 || c.TotalCap != 1400 || c.AcceptedAt.IsZero() {
		t.Fatal("missing payment or consent evidence", c.Status)
	}
	s.expect(1, "orders")
	s.expect(1, "recurring_bindings WHERE method_ref IS NOT NULL")
	s.expect(1, "payment_captures")
	peer.Lock()
	defer peer.Unlock()
	if peer.created != 1 || peer.confirmed != 1 {
		t.Fatal("duplicate provider request", peer.created, peer.confirmed)
	}
}

func TestPurchaseRequoteChanges(t *testing.T) {
	s := newWorkerShop(t, 1)
	first := s.run("sweep")
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='notified'")
	svc := service(roletest.Committed(t, s.DB, "../../../../../db/roles/storefront.sql", "editshop_"), s.ID, s.customer)
	ctx := t.Context()
	v := s.visit("")
	v.Customer = "ada"
	list, err := svc.Purchases(ctx, v)
	if err != nil || len(list.Contracts) != 1 {
		t.Fatal(err)
	}
	c := list.Contracts[0]
	change := PurchaseAction{Action: "address", Version: c.Version, Address: maps.Clone(c.Address)}
	change.Address["country"] = "FR"
	change.Address["state"] = "Île-de-France"
	change.Address["city"] = "Paris"
	change.Address["postcode"] = "75001"
	if _, err := svc.ChangePurchase(ctx, v, c.ID, change); !errors.Is(err, errPurchaseUnavailable) {
		t.Fatal("cross-market address", err)
	}
	change.Address = maps.Clone(c.Address)
	change.Address["address_1"] = "2 Main St"
	s.Exec("UPDATE shipping_options SET enabled=false")
	if _, err := svc.ChangePurchase(ctx, v, c.ID, change); !errors.Is(err, errPurchaseUnavailable) {
		t.Fatal("disabled delivery", err)
	}
	s.Exec("UPDATE shipping_options SET enabled=true")
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='notified'")
	list, err = svc.ChangePurchase(ctx, v, c.ID, change)
	if err != nil || list.Contracts[0].Address["address_1"] != "2 Main St" {
		t.Fatal("valid address", err)
	}
	if _, err = svc.ChangePurchase(ctx, v, c.ID, change); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("stale edit", err)
	}
	s.expect(1, "purchase_cycles WHERE cycle=2 AND status='skipped'")
	if next := s.run("sweep"); next == first || !strings.Contains(next, "notice ") {
		t.Fatal("missing replacement notice")
	}
	freq := PurchaseAction{Action: "frequency", Version: c.Version + 1, Weeks: 6, Date: time.Now().UTC().AddDate(0, 0, 12).Format(time.DateOnly)}
	list, err = svc.ChangePurchase(ctx, v, c.ID, freq)
	if err != nil || list.Contracts[0].Weeks != 6 {
		t.Fatal("schedule", err)
	}
	s.expect(1, "purchase_cycles WHERE cycle=3 AND status='skipped'")
	s.Exec("UPDATE commerce.purchase_contracts SET next_due_at=now()+interval '95 hours'")
	s.run("sweep", "sweep")
	s.expect(1, "purchase_cycles WHERE cycle=4 AND status='notified' AND due_at-notice_at>=interval '72 hours'")
	s.expect(0, "orders")
	s.expect(0, "purchase_attempts")
}
