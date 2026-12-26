package cart

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestPurchaseContractLifecycle(t *testing.T) {
	ctx := t.Context()
	s, svc, product, _, selectGrant := cardShop(t, &shopperProvider{})
	selectGrant()
	another := s.Product("Ordinary", "ordinary", "8")
	_, token := s.add(t, "", another, 1)
	v := s.visit(token)
	v.Customer = "ada"
	s.Exec(`UPDATE store_markets SET markets=jsonb_set(markets,'{0,languages}','["en_US","fr_FR"]')`)
	v.Locale = "fr_FR"
	v.Shopper = storeapi.Shopper{IP: "198.51.100.20"}
	plan := uuid.New()
	s.Exec("UPDATE commerce.purchase_settings SET enrolling=true")
	s.Exec("INSERT INTO commerce.purchase_plans(id,product_id,market_id,currency,enrolling) VALUES($1,$2,'us','USD',true)", plan, product)
	method := shippingMethod + strconv.FormatInt(s.ID64("SELECT id FROM shipping_options LIMIT 1"), 10)
	const translated = "Livraison toutes les quatre semaines"
	s.Exec(`INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms,terms_translations)
VALUES($1,1,4,1000,$2,'Reorder every four weeks',jsonb_build_object('fr_FR',$3::text))`, plan, method, translated)
	in := PurchaseInput{PlanID: plan, Quantity: 2, Timezone: "America/New_York", Address: map[string]string{"first_name": "Ada", "last_name": "Lovelace", "address_1": "1 Main St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}}
	s.Exec(`WITH f AS (INSERT INTO commerce.media_files(url,mime_type) VALUES('/media/coffee.png','image/png') RETURNING id)
 INSERT INTO commerce.product_media SELECT $1,id,1 FROM f`, product)
	plans, err := svc.PurchasePlans(ctx, v, product, 2)
	if err != nil || len(plans.Plans) != 1 || plans.Plans[0].Terms != translated || plans.Plans[0].Image != "/media/coffee.png" || plans.Plans[0].ProductTitle == "" || plans.Plans[0].Subtotal != 1800 || plans.Plans[0].Unit != 900 {
		t.Fatalf("plans: %+v %v", plans, err)
	}
	tooMany := in
	tooMany.Quantity = 6
	if _, err := svc.QuotePurchase(ctx, v, tooMany); !errors.Is(err, errOutOfStock) {
		t.Fatal("clamped stock", err)
	}
	quote, err := svc.QuotePurchase(ctx, v, in)
	if err != nil || quote.Terms != translated || quote.Total != 2300 || quote.Unit != 900 || quote.Shipping != 500 {
		t.Fatalf("quote: %+v %v", quote, err)
	}
	pay := PurchaseCheckout{PurchaseInput: in, ContactEmail: "ada@example.test", PaymentMethod: "pm_test", QuoteDigest: quote.QuoteDigest, IdempotencyKey: uuid.New()}
	if _, err = svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseInvalid) {
		t.Fatalf("no consent: %v", err)
	}
	pay.AcceptRecurring = true
	pay.Quantity = 1
	if _, err = svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseChanged) {
		t.Fatalf("changed: %v", err)
	}
	pay.Quantity = 2
	english := v
	english.Locale = "en_US"
	original, err := svc.QuotePurchase(ctx, english, in)
	if err != nil || original.Terms != "Reorder every four weeks" {
		t.Fatal("wrong original offer", err)
	}
	if _, err := svc.CheckoutPurchase(ctx, english, pay); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("accepted terms in another language", err)
	}
	// The native test provider has no reusable card API. The pending order
	// and consent evidence must still be durable before it is contacted.
	interrupted := v
	interrupted.Shopper.Challenge = "unverified"
	for range 2 {
		if _, err = svc.CheckoutPurchase(ctx, interrupted, pay); !errors.Is(err, errPayUnavailable) {
			t.Fatalf("missing admission must not leave an unsubmitted order pretending to process: %v", err)
		}
	}
	_, err = svc.CheckoutPurchase(ctx, v, pay)
	// A new translation is a new plan version. It cannot change the
	// agreement visible in the account or stop the original renewal.
	s.Exec(`INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms,terms_translations)
VALUES($1,2,4,1000,$2,'Reorder every four weeks','{"fr_FR":"Autre traduction"}')`, plan, method)
	s.Exec("UPDATE commerce.purchase_plans SET current_version=2")
	list, e := svc.Purchases(ctx, english)
	if e != nil || len(list.Contracts) != 1 || len(list.Contracts[0].Orders) != 1 {
		t.Fatalf("enrollment: %+v %v %v", list, e, err)
	}
	if list.Contracts[0].Terms != quote.Terms || list.Contracts[0].AcceptedAt.IsZero() {
		t.Fatal("missing consent details")
	}
	item := list.Contracts[0]
	if list.StripeKey != "pk_test_shop" || item.ProductTitle != plans.Plans[0].ProductTitle || item.FirstPaid || item.RetryOrder != "" || item.NoticeTotal != nil {
		t.Fatalf("wrong account details: %+v", item)
	}
	id := item.ID
	if _, err = svc.CheckoutPurchase(ctx, v, pay); err != nil && !errors.Is(err, errPaymentFailed) {
		t.Fatalf("replay: %v", err)
	}
	if n := s.Count("SELECT count(*) FROM commerce.orders"); n != 1 {
		t.Fatalf("duplicate orders: %d", n)
	}
	regular, _, err := svc.Cart(ctx, v, Change{})
	if err != nil || len(regular.Items) != 1 || regular.Items[0].ID != another || regular.Items[0].Quantity != 1 {
		t.Fatal("ordinary cart changed", err)
	}
	var key string
	if err := s.DB.QueryRow(ctx, "SELECT order_key FROM commerce.orders WHERE number=$1", list.Contracts[0].Orders[0]).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.PayOrder(ctx, v, 0, key, "", "cod", nil); !errors.Is(err, errNotPayable) {
		t.Fatal("accepted offline pay on purchase", err)
	}
	if n := s.Count("SELECT count(*) FROM commerce.customers WHERE accepts_marketing"); n != 0 {
		t.Fatal("purchase consent enabled marketing")
	}
	s.Exec("UPDATE commerce.purchase_cycles SET status='paid'")
	s.Exec("UPDATE commerce.purchase_contracts SET status='active',version=2,block_reason=''")
	s.Exec("UPDATE commerce.purchase_plans SET enrolling=false")
	jobs := roletest.Committed(t, s.DB, "../../../../../db/roles/jobs.sql", "purchasejobs_")
	tx, err := jobs.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// An intact translated snapshot cannot authorize a different source.
	s.Exec("UPDATE commerce.recurring_authorizations SET terms='wrong plan terms' WHERE contract_id=$1", id)
	if _, err := Renewal(ctx, tx, id, 2, false); !errors.Is(err, replenishment.ErrUnavailable) {
		t.Fatalf("renewed a mismatched agreement: %v", err)
	}
	s.Exec("UPDATE commerce.recurring_authorizations SET terms='Reorder every four weeks' WHERE contract_id=$1", id)
	result, err := Renewal(ctx, tx, id, 2, true)
	if err != nil || result.Quote != quote.Quote || result.Order <= 0 || result.Intent.Mode != "test" {
		t.Fatalf("renewal: %+v %v", result.Quote, err)
	}
	if err = tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Fatal(err)
	}
	s.Exec("INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status) SELECT id,2,next_due_at,2,1,'notified' FROM commerce.purchase_contracts")
	s.Exec(`UPDATE commerce.purchase_cycles SET notice_at=now(),notice_quote='{"unit":900,"shipping":500,"tax":0,"total":2300,"currency":"USD"}' WHERE cycle=2`)
	list, err = svc.Purchases(ctx, v)
	if err != nil || !list.Contracts[0].FirstPaid || list.Contracts[0].NoticeTotal == nil || *list.Contracts[0].NoticeTotal != 2300 {
		t.Fatalf("missing notice: %+v %v", list, err)
	}
	other := service(svc.deps.DB, s.ID, s.customer+1)
	other.deps.Payments = svc.deps.Payments
	if contracts, err := other.Purchases(ctx, v); err != nil || len(contracts.Contracts) != 0 {
		t.Fatal("foreign contract in account", err)
	}
	if _, err := other.ContinuePurchase(ctx, v, id, list.Contracts[0].Orders[0]); !errors.Is(err, errNoPayment) {
		t.Fatal("foreign order challenge", err)
	}
	if _, err := other.ReplacePurchaseCard(ctx, v, id, PurchaseCard{PaymentMethod: "pm_test", AcceptRecurring: true, Version: 2}); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("foreign customer changed card", err)
	}
	if _, err = other.ChangePurchase(ctx, v, id, PurchaseAction{Action: "cancel", Version: 2}); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("other customer changed contract", err)
	}
	list, err = svc.ChangePurchase(ctx, v, id, PurchaseAction{Action: "skip", Version: 2})
	if err != nil || !list.Contracts[0].NextDueAt.After(quote.NextDueAt) {
		t.Fatalf("skip: %v", err)
	}
	if n := s.Count("SELECT count(*) FROM commerce.purchase_cycles WHERE status='skipped'"); n != 1 {
		t.Fatal("stale notice")
	}
	if _, err = svc.ChangePurchase(ctx, v, id, PurchaseAction{Action: "pause", Version: 2}); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("stale revision", err)
	}
	s.Exec("INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status) SELECT id,3,next_due_at,3,1,'pending' FROM commerce.purchase_contracts")
	if _, err = svc.ChangePurchase(ctx, v, id, PurchaseAction{Action: "pause", Version: 3}); err != nil {
		t.Fatal(err)
	}
	if n := s.Count("SELECT count(*) FROM commerce.purchase_cycles WHERE cycle=3 AND status='skipped'"); n != 1 {
		t.Fatal("pending cycle survived pause")
	}
	date := time.Now().AddDate(0, 0, 12).Format(time.DateOnly)
	if _, err = svc.ChangePurchase(ctx, v, id, PurchaseAction{Action: "resume", Date: date, Version: 4}); err != nil {
		t.Fatal(err)
	}
	s.Exec("INSERT INTO commerce.recurring_bindings(contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref) VALUES ($1,1,'native','merchant','test',2,'cus_fixture','pm_fixture') ON CONFLICT DO NOTHING", id)
	fresh, err := svc.QuotePurchaseChange(ctx, v, id, PurchaseDate{Version: 5, Date: date})
	if err != nil || fresh.Terms != translated {
		t.Fatal("renewed against different terms", err)
	}
	change := PurchaseAction{Action: "authorize", Date: date, Version: 5, QuoteDigest: fresh.QuoteDigest}
	if _, err = svc.ChangePurchase(ctx, v, id, change); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("consent missing", err)
	}
	change.AcceptRecurring = true
	if _, err = svc.ChangePurchase(ctx, v, id, change); err != nil {
		t.Fatal("reauthorize", err)
	}
	if s.Count(`SELECT count(*) FROM commerce.recurring_authorizations WHERE locale='fr_FR' AND terms='Reorder every four weeks' AND displayed_terms='Livraison toutes les quatre semaines'`) != 2 {
		t.Fatal("both authorizations must preserve the original and displayed terms")
	}
	s.Exec("INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,admitted_at) SELECT id,4,next_due_at,6,2,'admitted',now() FROM commerce.purchase_contracts")
	if list, err = svc.ChangePurchase(ctx, v, id, PurchaseAction{Action: "cancel", Version: 6}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ChangePurchase(ctx, v, id, PurchaseAction{Action: "resume", Date: date, Version: 7}); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("resumed cancelled contract", err)
	}
	if !list.Contracts[0].Processing || list.Contracts[0].Status != "cancelled" {
		t.Fatal("cancellation hid an admitted payment")
	}
	if n := s.Count("SELECT count(*) FROM commerce.purchase_cycles WHERE cycle=4 AND status='admitted'"); n != 1 {
		t.Fatal("cancellation rewound an admitted payment")
	}
	if n := s.Count("SELECT count(*) FROM commerce.recurring_authorizations WHERE revoked_at IS NULL"); n != 0 {
		t.Fatal("authorization not revoked")
	}
}

func TestPurchaseDisplayPricesAndVariant(t *testing.T) {
	ctx := t.Context()
	s, svc, _, _, selectGrant := cardShop(t, &shopperProvider{})
	selectGrant()
	product := s.Variable("Coffee", "coffee", "Size", "Large")
	variant := s.Variant(product, "Large", "32", "publish")
	s.TrackVariant(variant, 6)
	s.Exec("UPDATE commerce.product_variants SET sale_price=27 WHERE id=$1", variant)
	s.Exec("UPDATE commerce.purchase_settings SET enrolling=true")
	plan, id := uuid.New(), uuid.New()
	s.Exec("INSERT INTO commerce.purchase_plans(id,product_id,variant_id,market_id,currency,enrolling) VALUES($1,$2,$3,'us','USD',true)", plan, product, variant)
	s.Exec("INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms) VALUES($1,1,4,2000,'example','Weekly delivery')", plan)
	v := s.visit("")
	v.Customer = "ada"
	plans, err := svc.PurchasePlans(ctx, v, product, 2)
	if err != nil || len(plans.Plans) != 1 || plans.Plans[0].OneTimeUnit != 2700 || plans.Plans[0].Unit != 2560 {
		t.Fatalf("expected sale and subscription prices: %+v %v", plans, err)
	}
	s.Exec("INSERT INTO commerce.purchase_contracts(id,customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks) VALUES($1,$2,$3,1,2,'{}','UTC',CURRENT_DATE,'09:00',4)", id, s.customer, plan)
	s.Exec("INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap) VALUES($1,1,'Delivery','en_US',2560,0,5120)", id)
	list, err := svc.Purchases(ctx, v)
	if err != nil || len(list.Contracts) != 1 || list.Contracts[0].VariantTitle != "Large" {
		t.Fatalf("missing variant: %+v %v", list, err)
	}
	s.Exec("UPDATE commerce.product_variants SET status='private' WHERE id=$1", variant)
	list, err = svc.Purchases(ctx, v)
	if err != nil || len(list.Contracts) != 1 || list.Contracts[0].VariantTitle != "" {
		t.Fatalf("exposed unpublished variant: %+v %v", list, err)
	}
}

func TestSamplePurchase(t *testing.T) {
	ctx := t.Context()
	s := newShop(t)
	product := s.Product("Coffee", "coffee", "10")
	s.TrackProduct(product, 10)
	v := s.visit("")
	v.Customer = "ada"
	plan := uuid.New()
	s.Exec("UPDATE commerce.purchase_settings SET enrolling=true")
	s.Exec("INSERT INTO commerce.purchase_plans(id,product_id,market_id,currency,enrolling) VALUES($1,$2,'us','USD',true)", plan, product)
	method := shippingMethod + strconv.FormatInt(s.ID64("SELECT id FROM shipping_options LIMIT 1"), 10)
	s.Exec("INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms) VALUES($1,1,4,1000,$2,'Sample only')", plan, method)
	s.Exec("UPDATE stores SET samples_installed=true,password_enabled=true,sample_payment=true")
	if list, err := s.svc.PurchasePlans(ctx, v, product, 2); err != nil || len(list.Plans) != 1 {
		t.Fatal("missing sample plan", err)
	}
	in := PurchaseInput{PlanID: plan, Quantity: 2, Timezone: "America/New_York"}
	if _, err := s.svc.QuotePurchase(ctx, v, in); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("missing address", err)
	}
	in.Address = map[string]string{"first_name": "Sample", "last_name": "Buyer", "address_1": "1 Example St", "city": "Austin", "state": "TX", "postcode": "73301", "country": "US"}
	in.BillingAddress = map[string]string{"country": "US"}
	if _, err := s.svc.QuotePurchase(ctx, v, in); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("incomplete billing address", err)
	}
	in.BillingAddress = map[string]string{"first_name": "Billing", "last_name": "Buyer", "address_1": "2 Example St", "city": "Dallas", "state": "TX", "postcode": "75201", "country": "US"}
	quote, err := s.svc.QuotePurchase(ctx, v, in)
	if err != nil || quote.ShippingMethodName != "Standard" || quote.Shipping != 500 || quote.Total != 2300 {
		t.Fatal("delivery quote", quote, err)
	}
	pay := PurchaseCheckout{PurchaseInput: in, PaymentMethod: "merqa_test:1", QuoteDigest: quote.QuoteDigest, IdempotencyKey: uuid.New(), AcceptRecurring: true}
	for _, email := range []string{"", "buyer", "bad.address@localhost", "Buyer <buyer@example.test>"} {
		pay.ContactEmail = email
		if _, err = s.svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseInvalid) {
			t.Fatal("invalid contact accepted", err)
		}
	}
	pay.ContactEmail = "buyer@example.test"
	s.Customer(pay.ContactEmail)
	withoutConsent := pay
	withoutConsent.AcceptRecurring = false
	if _, err = s.svc.CheckoutPurchase(ctx, v, withoutConsent); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("subscription accepted without agreement", err)
	}
	pay.CustomerNote = strings.Repeat("a", 2001)
	if _, err = s.svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseInvalid) {
		t.Fatal("oversized note", err)
	}
	pay.CustomerNote = "Leave at the door"
	in.BillingAddress["city"] = "Austin"
	if _, err = s.svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("changed billing address", err)
	}
	in.BillingAddress["city"] = "Dallas"
	in.Address["city"] = "Dallas"
	if _, err = s.svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("changed address", err)
	}
	in.Address["city"] = "Austin"
	for _, tc := range []struct{ method, code string }{{"merqa_test:2", "payment_failed"}, {"merqa_test:3", "checkout_unavailable"}, {"merqa_test:12", "invalid_purchase"}, {"pm_fake", "purchase_unavailable"}} {
		pay.PaymentMethod = tc.method
		if _, err = s.svc.CheckoutPurchase(ctx, v, pay); refused(err) != tc.code {
			t.Fatal(tc, err)
		}
	}
	if s.Count("SELECT count(*) FROM commerce.orders") != 0 || s.Count("SELECT count(*) FROM commerce.purchase_contracts") != 0 {
		t.Fatal("failed scenario committed")
	}
	pay.PaymentMethod = "merqa_test:1"
	for range 2 {
		result, err := s.svc.CheckoutPurchase(ctx, v, pay)
		if err != nil || result.Payment.Status != "success" {
			t.Fatal(result, err)
		}
	}
	if s.Count(`SELECT count(*) FROM commerce.orders WHERE customer_id=$1 AND billing_address->>'email'=$2
		AND billing_address->>'city'='Dallas' AND shipping_address->>'city'='Austin' AND customer_note=$3`, s.customer, pay.ContactEmail, pay.CustomerNote) != 1 {
		t.Fatal("order contact, identity, billing, shipping or note changed")
	}
	replay := pay
	replay.ContactEmail = "other@example.test"
	if _, err = s.svc.CheckoutPurchase(ctx, v, replay); !errors.Is(err, errPurchaseChanged) {
		t.Fatal("replayed with a different contact", err)
	}
	list, err := s.svc.Purchases(ctx, v)
	if err != nil || len(list.Contracts) != 1 || !list.Contracts[0].SampleOrder || !list.Contracts[0].FirstPaid || list.Contracts[0].Status != "active" || len(list.Contracts[0].Orders) != 1 || list.Contracts[0].ShippingCap != 500 || s.Count("SELECT count(*) FROM commerce.orders WHERE payment_method='merqa_test' AND funds_state='paid'") != 1 {
		t.Fatal(list, err)
	}
	c := list.Contracts[0]
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, renewErr := Renewal(ctx, tx, c.ID, 2, true)
	_ = tx.Rollback(ctx)
	if !errors.Is(renewErr, replenishment.ErrUnavailable) {
		t.Fatal("sample agreement allowed a provider renewal", renewErr)
	}
	if _, err = s.svc.ChangePurchase(ctx, v, c.ID, PurchaseAction{Version: c.Version, Action: "skip"}); err != nil {
		t.Fatal(err)
	}
	s.Exec("UPDATE stores SET password_enabled=false")
	pay.IdempotencyKey = uuid.New()
	if _, err = s.svc.CheckoutPurchase(ctx, v, pay); !errors.Is(err, errPurchaseUnavailable) {
		t.Fatal("accepted after launch", err)
	}
}
