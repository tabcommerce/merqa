package cart

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"tabcommerce.io/domain/commerce/nativesource"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	paytest "tabcommerce.io/api/testdata/checkout"
	ledger "tabcommerce.io/domain/payments"
	jobtest "tabcommerce.io/jobs/testdata/checkout"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/storefront/internal/storeapi"
)

// paymentledgerProvider is what the Payments process asks of a provider before it knows its kind.
type paymentledgerProvider interface {
	Create(context.Context, provider.Attempt, string) (string, error)
}

// shopperProvider stands in for the card provider: it counts what Payments asks of it and captures
// the one payment it was asked to create and confirm.
type shopperProvider struct {
	amount            int64
	creates, confirms int
	// lost is how many answers of the provider go missing after it captured the payment.
	lost int
}

func (p *shopperProvider) Create(_ context.Context, a provider.Attempt, id string) (string, error) {
	if a.Amount.Minor != p.amount || id == "" {
		return "", provider.ErrMismatch
	}
	p.creates++
	return "pi_original", nil
}

func (p *shopperProvider) Confirm(_ context.Context, _ provider.Attempt, ref, id, method string) error {
	if ref != "pi_original" || id == "" || method != "pm_test" {
		return provider.ErrMismatch
	}
	p.confirms++
	return nil
}

func (p *shopperProvider) Lookup(_ context.Context, a provider.Attempt, ref string) (provider.Observation, error) {
	if p.confirms != 1 || ref != "pi_original" {
		return provider.Observation{}, provider.ErrMismatch
	}
	if p.lost > 0 {
		p.lost--
		return provider.Observation{}, errors.New("provider answer lost")
	}
	return provider.Observation{Reference: ref, State: provider.Captured, Amount: a.Amount}, nil
}

func (*shopperProvider) Cancel(context.Context, provider.Attempt, string, string) error {
	return provider.ErrInvalid
}

func (*shopperProvider) Recover(context.Context, provider.Attempt) (provider.Observation, error) {
	return provider.Observation{}, provider.ErrInvalid
}

// processes starts Jobs and Payments, each on its own database role, and answers the Storefront's
// service on the Storefront role with its signed client to Payments.
func (s shop) processes(t *testing.T, db *pgxpool.Pool, merchant provider.Merchant, gateway paymentledgerProvider) *Service {
	t.Helper()
	role := func(name string) string { return "../../../../../db/roles/" + name + ".sql" }
	jobs := httptest.NewServer(jobtest.Jobs(roletest.Committed(t, db, role("jobs"), "p4jobs_")))
	t.Cleanup(jobs.Close)
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pay := httptest.NewServer(paytest.Payments(roletest.Committed(t, db, role("payments"), "p4pay_"), public, netip.MustParseAddrPort(strings.TrimPrefix(jobs.URL, "http://")), merchant, gateway))
	t.Cleanup(pay.Close)
	client, err := ledger.NewCheckoutClient(strings.TrimPrefix(pay.URL, "http://"), private)
	if err != nil {
		t.Fatal(err)
	}
	svc := service(roletest.Committed(t, db, role("storefront"), "p4sf_"), s.ID, s.customer)
	svc.deps.Payments = client
	return svc
}

// cardShop is a shop with five tracked tees whose merchant enrolled a Stripe test account (generation 2).
// The account takes payments once select is called.
func cardShop(t *testing.T, gateway paymentledgerProvider) (s shop, svc *Service, tee int64, account string, selectGrant func()) {
	t.Helper()
	return providerShop(t, gateway, "stripe")
}

func providerShop(t *testing.T, gateway paymentledgerProvider, name string) (s shop, svc *Service, tee int64, account string, selectGrant func()) {
	t.Helper()
	s = newShop(t)
	tee = s.Product("Tee", "tee", "10")
	s.TrackProduct(tee, 5)
	account = "acct_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	source := hex.EncodeToString(nativesource.OriginKey(s.ID))
	s.Exec(`INSERT INTO commerce.payment_grants(provider, mode, generation, source, merchant, sealed, checkout_publishable_key)
	        VALUES ($3, 'test', 2, $1, $2, 'fixture', CASE WHEN $3='stripe' THEN 'pk_test_shop' ELSE '' END)`, source, account, name)
	svc = s.processes(t, s.DB, provider.Merchant{Store: s.ID.String(), Provider: name, Mode: "test", Source: source, Account: account, Generation: 2}, gateway)
	return s, svc, tee, account, func() {
		s.Exec(`UPDATE commerce.payment_grants SET checkout_selection = 'selected' WHERE provider = $1`, name)
	}
}

// card is a card payment of the visit's cart as the checkout page submits it.
func card(total int64, method string) storeapi.SubmitInput {
	return storeapi.SubmitInput{BillingAddress: home, ShippingAddress: home, PaymentMethod: "merqa_stripe", ExpectedTotal: total,
		PaymentData: []storeapi.KeyValue{{Key: "merqa_payment_method", Value: method}, {Key: "merqa_checkout_generation", Value: "2"}}}
}

// A shopper pays by card on the store's own checkout: the Storefront places the order unpaid and asks
// Payments once; Payments has Jobs reserve the stock, charges the provider once and has Jobs settle the
// order. The money and the stock each land exactly once, however often the shopper's browser repeats.
func TestOriginalShopperSubmitThroughPaymentsAndJobs(t *testing.T) {
	ctx := t.Context()
	gateway := &shopperProvider{}
	s, svc, tee, account, selectGrant := cardShop(t, gateway)

	_, token := s.add(t, "", tee, 2)
	total := s.addressed(t, token).Cart.Total // 20.00 + 5.00
	gateway.amount = total
	v := s.visit(token)
	v.Customer = "ada"
	v.Tracking = s.browser(true)
	s.Exec(`UPDATE commerce.customers SET accepts_marketing=true;
		INSERT INTO public.klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','key',true,now())`)
	v.Shopper = storeapi.Shopper{IP: "198.51.100.20"}
	in := card(total, "pm_test")

	// An enrolled account the merchant has not selected for checkout takes no payment and places no order.
	if _, _, err := svc.Submit(ctx, v, in); refused(err) != "payment_method_unavailable" {
		t.Fatalf("unselected provider: %v", err)
	}
	if form, err := svc.CheckoutForm(ctx, v); err != nil || len(form.PaymentMethods) != 2 {
		t.Fatalf("methods before selection: %+v %v", form, err)
	}
	selectGrant()
	form, err := svc.CheckoutForm(ctx, v)
	if err != nil || len(form.PaymentMethods) != 3 || form.PaymentMethods[0].ID != "merqa_stripe" || form.PaymentMethods[0].Component != "stripe" ||
		form.PaymentMethods[0].Config["publishable_key"] != "pk_test_shop" || form.PaymentMethods[0].Config["stripe_account"] != account || form.PaymentMethods[0].Config["checkout_generation"] != "2" {
		t.Fatalf("selected provider method: %+v %v", form, err)
	}
	// A page loaded before the merchant changed the provider's settings is refused before anything is placed.
	stale := in
	stale.PaymentData = []storeapi.KeyValue{{Key: "merqa_payment_method", Value: "pm_test"}, {Key: "merqa_checkout_generation", Value: "1"}}
	if _, _, err := svc.Submit(ctx, v, stale); refused(err) != "payment_settings_changed" {
		t.Fatalf("stale page: %v", err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders`); n != 0 || gateway.creates != 0 {
		t.Fatalf("a refused submit placed %d orders and asked the provider %d times", n, gateway.creates)
	}

	// The provider captures the payment and its answer is lost: the shopper is told nothing is confirmed,
	// the order is placed once and waits, and no second payment is ever started.
	gateway.lost = 1
	if _, _, err := svc.Submit(ctx, v, in); refused(err) != "checkout_unconfirmed" {
		t.Fatalf("lost provider answer: %v", err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders WHERE order_state = 'pending' AND funds_state = 'unpaid'`); n != 1 || gateway.creates != 1 || gateway.confirms != 1 {
		t.Fatalf("after the lost answer: %d waiting orders, provider asked to create %d and confirm %d", n, gateway.creates, gateway.confirms)
	}
	if waits, err := svc.Status(ctx, v); err != nil || waits.Order == nil || waits.Order.Status != "pending" {
		t.Fatalf("status while unconfirmed: %+v %v", waits, err)
	}
	if left, held := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee), s.Count(`SELECT sum(quantity) FROM commerce.stock_holds`); left != 5 || held != 2 {
		t.Fatalf("while unconfirmed: %d units left, %d held", left, held)
	}

	if n := s.Count(`SELECT count(*) FROM klaviyo_deliveries WHERE kind='order.created'`); n != 1 {
		t.Fatalf("placed order admissions before payment recovery: %d", n)
	}
	// The browser repeats the submit: the same payment is recovered, then answered again.
	var first *storeapi.Result
	for range 2 {
		out, kept, err := svc.Submit(ctx, v, in)
		if err != nil || out == nil || kept != "" || out.Payment.Status != "success" || out.Order.Status != "processing" || out.Order.Number == "" ||
			out.Order.ReceivedURL != "/checkouts/thank-you?key="+out.Order.Key {
			t.Fatalf("shopper checkout: %+v %q %v (provider asked %d times)", out, kept, err, gateway.creates)
		}
		if first == nil {
			first = out
		} else if out.Order != first.Order {
			t.Fatalf("a repeated submit answered another order: %+v, first %+v", out.Order, first.Order)
		}
	}
	order, _ := strconv.ParseInt(first.Order.ID, 10, 64)
	for _, topic := range []string{"order.created", "order.paid"} {
		if n := s.Count(`SELECT count(*) FROM klaviyo_deliveries WHERE kind=$1`, topic); n != 1 {
			t.Fatalf("%s admissions after settlement and retries: %d", topic, n)
		}
	}

	status, err := svc.Status(ctx, v)
	if err != nil || status.Order == nil || status.Order.Status != "processing" || status.Order.NeedsPayment {
		t.Fatalf("checkout status: %+v %v", status, err)
	}
	done, _, err := svc.CompletePayment(ctx, v)
	if err != nil || done.Payment.Status != "success" || done.Order != first.Order {
		t.Fatalf("completion: %+v %v", done, err)
	}
	resumed, err := svc.FinancialResume(ctx, v, first.Order.Key)
	if err != nil || resumed.Payment.Status != "success" {
		t.Fatalf("resume of a paid order: %+v %v", resumed, err)
	}
	// Another shopper's cart, or a wrong order key, reaches nothing of this payment.
	_, foreignToken := s.add(t, "", tee, 1)
	foreign := s.visit(foreignToken)
	foreign.Shopper = v.Shopper
	if _, _, err := svc.CompletePayment(ctx, foreign); refused(err) != "no_payment" {
		t.Fatalf("foreign cart completion: %v", err)
	}
	if _, err := svc.FinancialResume(ctx, v, "foreign-order-key"); refused(err) != "no_payment" {
		t.Fatalf("foreign key resume: %v", err)
	}

	// The money: one provider payment, one capture, the order paid once.
	var state, funds, stock, reference string
	var version int64
	if err := s.DB.QueryRow(ctx, `SELECT order_state, funds_state, stock_state, provider_reference, version FROM commerce.orders WHERE id = $1 AND paid_at IS NOT NULL`, order).Scan(&state, &funds, &stock, &reference, &version); err != nil {
		t.Fatal(err)
	}
	if state != "processing" || funds != "paid" || stock != "reduced" || reference != "pi_original" || version != 3 {
		t.Fatalf("order: %s %s %s %s v%d", state, funds, stock, reference, version)
	}
	if gateway.creates != 1 || gateway.confirms != 1 {
		t.Fatalf("provider asked to create %d and confirm %d payments", gateway.creates, gateway.confirms)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.payment_captures WHERE woo_order_id = $1 AND payment_reference = 'pi_original' AND captured_minor = $2`, order, total); n != 1 {
		t.Fatalf("captures: %d", n)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders`); n != 1 {
		t.Fatalf("orders: %d", n)
	}
	// The stock: reserved once, deducted once, nothing left held.
	if n := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee); n != 3 {
		t.Fatalf("stock left: %d", n)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.stock_movements WHERE reference_kind = 'order' AND reference_id = $1::bigint::text AND delta = -2`, order); n != 1 {
		t.Fatalf("stock movements: %d", n)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.stock_holds`); n != 0 {
		t.Fatalf("holds left: %d", n)
	}
	if n := s.Count(`SELECT sum(deducted_qty) FROM commerce.order_lines WHERE order_id = $1`, order); n != 2 {
		t.Fatalf("deducted units: %d", n)
	}
	for action, want := range map[string]int64{"checkout.prepare": 1, "checkout.settle_paid": 1} {
		if n := s.Count(`SELECT count(*) FROM commerce.order_operation_receipts WHERE order_id = $1 AND action = $2`, order, action); n != want {
			t.Fatalf("%s receipts: %d", action, n)
		}
	}
}

// decliningProvider declines the card pm_declined and captures any other, one provider payment per attempt.
type decliningProvider struct {
	methods map[string]string
	creates int
}

func (p *decliningProvider) Create(_ context.Context, _ provider.Attempt, id string) (string, error) {
	if id == "" {
		return "", provider.ErrMismatch
	}
	p.creates++
	return "pi_" + strconv.Itoa(p.creates), nil
}

func (p *decliningProvider) Confirm(_ context.Context, _ provider.Attempt, ref, _, method string) error {
	if _, confirmed := p.methods[ref]; confirmed || method == "" {
		return provider.ErrMismatch
	}
	p.methods[ref] = method
	return nil
}

func (p *decliningProvider) Lookup(_ context.Context, a provider.Attempt, ref string) (provider.Observation, error) {
	switch p.methods[ref] {
	case "":
		return provider.Observation{}, provider.ErrMismatch
	case "pm_declined":
		return provider.Observation{Reference: ref, State: provider.AwaitingMethod, Amount: a.Amount}, nil
	}
	return provider.Observation{Reference: ref, State: provider.Captured, Amount: a.Amount}, nil
}

func (p *decliningProvider) DeclinedMethod(_ context.Context, _ provider.Attempt, ref string) (string, error) {
	if p.methods[ref] == "pm_declined" {
		return "pm_declined", nil
	}
	return "", nil
}

func (*decliningProvider) Cancel(context.Context, provider.Attempt, string, string) error {
	return provider.ErrInvalid
}

func (*decliningProvider) Recover(context.Context, provider.Attempt) (provider.Observation, error) {
	return provider.Observation{}, provider.ErrInvalid
}

// A declined card charges nothing and gives the reserved stock back; the same order is then paid with
// another card, once.
func TestDeclinedCardIsPaidAgainWithAnotherCard(t *testing.T) {
	ctx := t.Context()
	gateway := &decliningProvider{methods: map[string]string{}}
	s, svc, tee, _, selectGrant := cardShop(t, gateway)
	selectGrant()
	_, token := s.add(t, "", tee, 2)
	total := s.addressed(t, token).Cart.Total
	v := s.visit(token)
	v.Shopper = storeapi.Shopper{IP: "198.51.100.21"}

	// The decline is answered as often as the same card is sent; the provider is asked once.
	for range 2 {
		if _, _, err := svc.Submit(ctx, v, card(total, "pm_declined")); refused(err) != "payment_failed" {
			t.Fatalf("declined card: %v", err)
		}
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders WHERE order_state = 'failed' AND funds_state = 'unpaid' AND paid_at IS NULL`); n != 1 || gateway.creates != 1 {
		t.Fatalf("after the decline: %d failed orders, provider asked %d times", n, gateway.creates)
	}
	if left, held := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee), s.Count(`SELECT count(*) FROM commerce.stock_holds`); left != 5 || held != 0 {
		t.Fatalf("after the decline: %d units left, %d holds", left, held)
	}
	if status, err := svc.Status(ctx, v); err != nil || status.Order == nil || status.Order.Status != "failed" || !status.Order.NeedsPayment {
		t.Fatalf("status after the decline: %+v %v", status, err)
	}

	// The checkout page refreshes the address before collecting a new card.
	for range 2 {
		if c, kept, err := svc.Cart(ctx, v, Change{}); err != nil || kept != token || c.Total != total {
			t.Fatalf("cart after decline: %+v %q %v", c, kept, err)
		}
		if next := s.addressed(t, token); next.Cart.Total != total {
			t.Fatal("retry lost the original selection")
		}
	}
	if _, _, err := svc.Submit(ctx, v, card(total+1, "pm_good")); err == nil || gateway.creates != 1 {
		t.Fatal("stale total reached the provider")
	}
	var paid *storeapi.Result
	for range 2 {
		out, kept, err := svc.Submit(ctx, v, card(total, "pm_good"))
		if err != nil || out.Payment.Status != "success" || out.Order.Status != "processing" || kept != "" {
			t.Fatalf("second card: %+v %q %v", out, kept, err)
		}
		paid = out
	}
	order, _ := strconv.ParseInt(paid.Order.ID, 10, 64)
	if n := s.Count(`SELECT count(*) FROM commerce.orders`); n != 1 || gateway.creates != 2 {
		t.Fatalf("after the second card: %d orders, provider asked %d times", n, gateway.creates)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders WHERE id = $1 AND funds_state = 'paid' AND provider_reference = 'pi_2' AND version = 5`, order); n != 1 {
		t.Fatal("the order is not paid once by the second card")
	}
	if n := s.Count(`SELECT count(*) FROM commerce.payment_captures WHERE woo_order_id = $1`, order); n != 1 {
		t.Fatalf("captures: %d", n)
	}
	if left, held := s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id = $1`, tee), s.Count(`SELECT count(*) FROM commerce.stock_holds`); left != 3 || held != 0 {
		t.Fatalf("after the second card: %d units left, %d holds", left, held)
	}
	if c, _, err := svc.Cart(ctx, v, Change{}); err != nil || len(c.Items) != 0 {
		t.Fatal("paid selection reappeared")
	}

}

type shopperWallet struct {
	approved          bool
	creates, captures int
}

func (w *shopperWallet) Create(context.Context, provider.Attempt, string) (string, error) {
	w.creates++
	return "ORDER1", nil
}
func (w *shopperWallet) CheckoutOrder(_ context.Context, a provider.Attempt, ref string) (provider.Observation, error) {
	state := provider.RequiresAction
	if w.approved {
		state = provider.WalletApproved
	}
	return provider.Observation{Reference: ref, State: state, Amount: a.Amount}, nil
}
func (*shopperWallet) ApprovalURL(context.Context, provider.Attempt, string) (string, error) {
	return "https://www.sandbox.paypal.com/checkoutnow?token=ORDER1", nil
}
func (*shopperWallet) Abandon(context.Context, provider.Attempt, string) (provider.Observation, error) {
	return provider.Observation{}, provider.ErrInvalid
}
func (w *shopperWallet) LookupCapture(_ context.Context, a provider.Attempt, ref string) (provider.Observation, error) {
	if ref != "ORDER1" || w.captures != 1 {
		return provider.Observation{}, provider.ErrMismatch
	}
	return provider.Observation{Reference: "CAP1", State: provider.Captured, Amount: a.Amount}, nil
}
func (w *shopperWallet) Capture(ctx context.Context, a provider.Attempt, ref, command string, renew func(context.Context, provider.Attempt, string, string) error) error {
	if !w.approved {
		return provider.ErrInvalid
	}
	if err := renew(ctx, a, ref, command); err != nil {
		return err
	}
	w.captures++
	return nil
}

func TestShopperApprovesWalletThenResumesOriginalOrder(t *testing.T) {
	wallet := &shopperWallet{}
	s, svc, tee, _, selectGrant := providerShop(t, wallet, "paypal")
	selectGrant()
	_, token := s.add(t, "", tee, 1)
	v := s.visit(token)
	v.Shopper = storeapi.Shopper{IP: "198.51.100.22"}
	in := card(s.addressed(t, token).Cart.Total, "")
	in.PaymentMethod = "merqa_paypal"
	in.PaymentData = in.PaymentData[1:]
	pending, kept, err := svc.Submit(t.Context(), v, in)
	if err != nil || kept != token || pending.Payment.NextAction == nil || pending.Payment.NextAction.Data["approval_url"] != "https://www.sandbox.paypal.com/checkoutnow?token=ORDER1" {
		t.Fatalf("approval step: %+v %v", pending, err)
	}
	wallet.approved = true
	for range 2 {
		paid, err := svc.FinancialResume(t.Context(), v, pending.Order.Key)
		if err != nil || paid.Payment.Status != "success" {
			var journal string
			s.DB.QueryRow(t.Context(), `SELECT string_agg(operation||':'||state,',' ORDER BY created_at) FROM commerce.checkout_commands`).Scan(&journal)
			t.Fatalf("resume: %+v %v, journal %s, captures %d", paid, err, journal, wallet.captures)
		}
	}
	if wallet.creates != 1 || wallet.captures != 1 || s.Count(`SELECT count(*) FROM commerce.payment_captures WHERE payment_reference='CAP1' AND provider_order='ORDER1'`) != 1 || s.Count(`SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1`, tee) != 4 {
		t.Fatalf("wallet creates %d captures %d", wallet.creates, wallet.captures)
	}
}

func TestCheckoutAllocationsRejectUnaccountedAmount(t *testing.T) {
	parts := []*amount{{micro: 1_000_000}, {micro: 1_000_000}}
	if allocate(parts, 100) {
		t.Fatal("unaccounted amount allocated to refundable lines")
	}
}

func TestRateLimitedCheckoutLeavesUnattemptedOrder(t *testing.T) {
	ctx := t.Context()
	s, svc, tee, _, selectGrant := cardShop(t, &shopperProvider{})
	selectGrant()
	// A rolled-back placement consumes its number before the next checkout.
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rolledBack int64
	if err = tx.QueryRow(ctx, `INSERT INTO commerce.orders DEFAULT VALUES RETURNING id`).Scan(&rolledBack); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }))
	t.Cleanup(peer.Close)
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.deps.Payments, err = ledger.NewCheckoutClient(strings.TrimPrefix(peer.URL, "http://"), key)
	if err != nil {
		t.Fatal(err)
	}
	_, token := s.add(t, "", tee, 1)
	total := s.addressed(t, token).Cart.Total
	v := s.visit(token)
	v.Shopper.IP = "198.51.100.20"
	_, _, err = svc.Submit(ctx, v, card(total, "pm_test"))
	var refusal *storeapi.CheckoutError
	if !errors.As(err, &refusal) || refusal.Status != 429 || refusal.Code != "payment_rate_limited" {
		t.Fatal(err)
	}
	var number string
	var id int64
	if err = s.DB.QueryRow(ctx, `SELECT number,id FROM commerce.orders WHERE order_state='pending' AND funds_state='unpaid' AND stock_state='none' AND payment_method='merqa_stripe'
 AND NOT EXISTS(SELECT FROM commerce.checkout_attempts)`).Scan(&number, &id); err != nil || id <= rolledBack || number != strconv.FormatInt(id, 10) {
		t.Fatal(id, number, err)
	}
}

func TestNewProductShipsToGermany(t *testing.T) {
	s := newShop(t)
	s.Markets(`[{"id":"de","primary":true,"countries":["DE"],"currency":"EUR","currency_decimals":2,"rate":"1","rounding":"none","languages":["de_DE"]}]`)
	s.Exec(`UPDATE commerce.store_settings SET base_country='DE',currency='EUR'`)
	s.TaxRate("DE", "", "", "19", 1, false, false)
	s.FlatShipping("de", "Standard", "4.90")
	product, err := paytest.CreateStockedProduct(t.Context(), s.DB, s.ID, "Linen Shirt", "59", 25)
	if err != nil {
		t.Fatal(err)
	}
	s.Exec(`UPDATE commerce.products SET regular_price=69,sale_price=59 WHERE id=$1`, product)
	v := Visit{Host: "shop.test", Market: "de", Locale: "de_DE"}
	c, token, err := s.svc.Cart(t.Context(), v, Change{Add: product, Quantity: 1})
	if err != nil || c.Subtotal != 7021 || !c.TaxIncluded || len(c.Items) != 1 || c.Items[0].CompareAtSubtotal == nil || *c.Items[0].CompareAtSubtotal != 8211 {
		t.Fatal(c, err)
	}
	v.Token = token
	address := map[string]any{"country": "DE", "postcode": "10115", "city": "Berlin", "address_1": "Platz 1", "first_name": "Ada", "last_name": "Beispiel", "email": "buyer@example.test"}
	q, _, err := s.svc.UpdateCustomer(t.Context(), v, storeapi.CustomerInput{BillingAddress: address, ShippingAddress: address})
	if err != nil || q.Cart.ShippingTotal != 490 {
		t.Fatal(q, err)
	}
	result, _, err := s.svc.Submit(t.Context(), v, storeapi.SubmitInput{BillingAddress: address, ShippingAddress: address, PaymentMethod: "cod", ExpectedTotal: q.Cart.Total})
	if err != nil || result.Order.Number == "" {
		t.Fatal(result, err)
	}
	if left := s.Count(`SELECT sum(quantity) FROM commerce.stock_balances WHERE owner_id=$1 AND location_id>0`, product); left != 24 {
		t.Fatal(left)
	}
}

func TestUnassignedStockExplainsAddressRefusal(t *testing.T) {
	s := newShop(t)
	id := s.Product("Book", "book", "59")
	s.Location(0, "")
	s.Location(1, "US")
	s.Location(2, "US")
	s.Exec(`UPDATE commerce.products SET manage_stock=true WHERE id=$1`, id)
	s.Balance(id, 0, 3)
	_, token := s.add(t, "", id, 1)
	_, _, err := s.svc.UpdateCustomer(t.Context(), s.visit(token), storeapi.CustomerInput{BillingAddress: home, ShippingAddress: home})
	if !errors.Is(err, ErrStockUnassigned) || !strings.Contains(err.Error(), "3 unassigned") {
		t.Fatal(err)
	}
}
