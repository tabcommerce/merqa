package paymentledger

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/api/testdata/nativeorder"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type stripePurchaseFixture struct {
	test                                        *testing.T
	binding, future, ref                        string
	created, confirmed                          int
	captured, cancelled                         bool
	retry, declined                             bool
	beforeConfirm, afterAdmission               func()
	declineFirst, unbound, shortfall, challenge bool
	setupStatus                                 string
}

func (f *stripePurchaseFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	var reply string
	switch path := r.URL.Path; path {
	case "/v1/account":
		reply = `{"id":"acct_one","object":"account"}`
	case "/v1/customers":
		reply = `{"id":"cus_one","object":"customer","livemode":false}`
	case "/v1/payment_methods/pm_new":
		reply = `{"id":"pm_new","customer":"cus_one","object":"payment_method","livemode":false,"type":"card"}`
	case "/v1/setup_intents", "/v1/setup_intents/seti_one":
		if path == "/v1/setup_intents" && (r.PostFormValue("customer") != "cus_one" || r.PostFormValue("payment_method") != "pm_new" || r.PostFormValue("usage") != "off_session") {
			f.test.Fatal("invalid replacement request")
		}
		reply = fmt.Sprintf(`{"id":"seti_one","object":"setup_intent","customer":"cus_one","payment_method":"pm_new","usage":"off_session","status":%q,"livemode":false}`, f.setupStatus)
	case "/v1/payment_methods/pm_first":
		if f.unbound {
			return nil, io.ErrUnexpectedEOF
		}
		reply = `{"id":"pm_first","customer":"cus_one","object":"payment_method","livemode":false,"type":"card"}`
	case "/v1/payment_intents", "/v1/payment_intents/" + f.ref, "/v1/payment_intents/" + f.ref + "/confirm", "/v1/payment_intents/" + f.ref + "/cancel":
		if path == "/v1/payment_intents" {
			if f.retry && f.created == 2 && !f.cancelled {
				f.test.Fatal("declined intent was not retired before new payment")
			}
			f.created++
			f.declined = false
			f.cancelled = false
			f.ref = fmt.Sprintf("pi_%d", f.created)
			f.binding, f.future, f.captured = r.PostFormValue("metadata[merqa_attempt]"), r.PostFormValue("setup_future_usage"), false
			if r.PostFormValue("customer") != "cus_one" || r.PostFormValue("confirm") != "" {
				f.test.Fatal("unbound create")
			}
		} else if strings.HasSuffix(path, "/cancel") {
			f.cancelled = true
		} else if r.Method == http.MethodPost {
			f.confirmed++
			if f.afterAdmission != nil {
				f.afterAdmission()
				f.afterAdmission = nil
			}
			want := "pm_first"
			if f.retry && f.created == 3 {
				want = "pm_new"
			}
			if r.PostFormValue("payment_method") != want || (r.PostFormValue("off_session") == "true") != (f.future == "") {
				f.test.Fatal("wrong card or mode")
			}
			f.captured = true
			if f.created == 2 && f.retry || f.created == 1 && f.declineFirst {
				f.captured = false
				f.declined = true
			} else if f.created == 2 && !f.challenge {
				return nil, io.ErrUnexpectedEOF
			}
		} else if f.beforeConfirm != nil && !f.captured {
			f.beforeConfirm()
			f.beforeConfirm = nil
		}
		status, received, method := "requires_payment_method", 0, ""
		if f.cancelled {
			status = "canceled"
		} else if f.challenge && f.captured {
			status, method = "requires_action", "pm_first"
		} else if f.captured {
			status, received, method = "succeeded", 799, "pm_first"
			if f.retry && f.created == 3 {
				method = "pm_new"
			}
		}
		reply = fmt.Sprintf(`{"id":%q,"object":"payment_intent","status":%q,"livemode":false,"amount":799,"amount_received":%d,"currency":"usd","payment_method_types":["card"],"confirmation_method":"manual","capture_method":"automatic","customer":"cus_one","setup_future_usage":%q,"payment_method":%q,"metadata":{"merqa_attempt":%q}}`, f.ref, status, received, f.future, method, f.binding)
		if f.declined && !f.cancelled {
			reply = strings.TrimSuffix(reply, "}") + `,"last_payment_error":{"code":"card_declined","payment_method":{"id":"pm_first"}}}`
		}
	default:
		f.test.Fatalf("unexpected Stripe endpoint %s", path)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply)), Header: http.Header{}}, nil
}

type purchaseRig struct {
	t               *testing.T
	db              *pgxpool.Pool
	store, contract uuid.UUID
	now             time.Time
	quote           []byte
	exec            func(string, ...any)
	intent          func(string) CheckoutIntent
	order           int64
	grants          Grants
	merchant        provider.Merchant
	fixture         *stripePurchaseFixture
	resolve         CheckoutResolver
	d               CheckoutDriver
	a               CheckoutIntent
	pub             ed25519.PublicKey
	priv            ed25519.PrivateKey
	row             ledgerdb.PurchaseDispatchesRow
}

func newPurchaseRig(t *testing.T, retry bool) *purchaseRig {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	contract := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	expiry := now.Add(10 * time.Minute)
	quote := []byte(`{"unit":799,"tax":0,"shipping":0,"total":799,"currency":"USD"}`)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE commerce.purchase_settings SET enrolling=true,charging=true,notices=true")
	exec(`INSERT INTO commerce.purchase_plans(id,product_id,market_id,currency,enrolling) VALUES($1,17,'market','USD',true)`, contract)
	exec(`INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms) VALUES($1,1,4,0,'standard','terms')`, contract)
	exec(`INSERT INTO commerce.purchase_contracts(id,customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,next_due_at)
 VALUES($1,11,$1,1,1,'{}','UTC',current_date,'12:00',4,now()+interval '28 days')`, contract)
	exec(`INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap) VALUES($1,1,'terms','en',799,0,799)`, contract)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	r := &purchaseRig{t: t, db: db, store: store, contract: contract, now: now, quote: quote, exec: exec, grants: Grants{DB: db, Key: key},
		merchant: provider.Merchant{Store: store.String(), Source: "original", Provider: "stripe", Mode: "test", Account: "acct_one", Generation: 3}}
	r.selectGrant(r.merchant, "rk_test_fixture")
	intent := func(tender string) CheckoutIntent {
		checkout, order := nativeorder.Place(t, db, store, "USD", "7.99")
		r.order = order
		a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 1, Provider: "stripe", Mode: "test", Merchant: "acct_one", ConnectionGeneration: 3, Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour)}

		a.Inventory, _ = json.Marshal(map[string]int64{"Order": order})
		a.Quote, _ = json.Marshal(FrozenCheckout{Quote: checkoutwire.PrepareQuote{PaymentMethod: "merqa_stripe", Items: []checkoutwire.PrepareItem{{Product: 17, Quantity: 1, Total: "7.99"}}, Currency: "USD", Totals: map[string]string{"total": "7.99"}}, Fingerprint: strings.Repeat("a", 64), Minor: 799, Scale: 2, TenderDigest: ledger.CheckoutTenderDigest(tender), Issued: now, Expires: expiry})
		return a
	}
	a := intent("pm_first")
	exec(`INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,quote,checkout_id,order_id) VALUES($1,1,now(),1,1,'pending',$2,$3,$4)`, contract, quote, a.Checkout, r.order)
	fixture := &stripePurchaseFixture{test: t, retry: retry}
	resolve := func(ctx context.Context, m provider.Merchant) (CheckoutProvider, error) {
		g, err := r.grants.Load(ctx, m)
		if err != nil {
			return nil, err
		}
		return provider.NewStripeRestricted(ctx, m, g.Credential, fixture)
	}
	d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: expiry, Provider: PurchaseProviderAuthority(db, resolve, "pm_first"), Native: func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		order := r.order
		switch j.Work.Action {
		case ledger.Prepare:
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: j.NativeVersion + 1, LineIDs: checkoutwire.CheckoutLineIDs{Items: []int64{order}}, Native: &ledger.Native{Stock: ledger.Reserved, Woo: ledger.Pending, RenewAt: expiry.Add(-time.Minute), Until: expiry}}, nil
		case ledger.SettleFailed:
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: j.NativeVersion + 1, Native: &ledger.Native{Stock: ledger.Released, Woo: ledger.WooFailed}}, nil
		case ledger.Release:
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: 2, Native: &ledger.Native{Stock: ledger.Released, Woo: ledger.WooCancelled}}, nil
		case ledger.SettlePaid:
			if fixture.shortfall {
				return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: j.NativeVersion + 1, Native: &ledger.Native{Stock: ledger.Shortfall, Woo: ledger.Pending, Holds: ledger.StockShortfall}}, nil
			}
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: j.NativeVersion + 1, Native: &ledger.Native{Stock: ledger.Deducted, Woo: ledger.Paid, PaidMarker: true}}, nil
		default:
			t.Fatalf("unexpected native action %s", j.Work.Action)
			return CheckoutObservation{}, ErrCheckoutConflict
		}
	}}
	r.intent, r.fixture, r.resolve, r.d, r.a = intent, fixture, resolve, d, a
	return r
}
func (r *purchaseRig) selectGrant(merchant provider.Merchant, credential string) {
	ctx := r.t.Context()
	if err := r.grants.claimEnrollment(ctx, merchant); err != nil {
		r.t.Fatal(err)
	}
	if err := r.grants.Save(ctx, provider.Grant{Merchant: merchant, Credential: credential}, time.Time{}); err != nil {
		r.t.Fatal(err)
	}
	r.exec("UPDATE commerce.payment_grants SET checkout_selection='selected' WHERE generation=$1", merchant.Generation)
}

func (r *purchaseRig) enroll() {
	t, ctx, d, a, store := r.t, r.t.Context(), r.d, r.a, r.store
	if err := d.AdmitCheckout(ctx, a); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, _, err := d.BuyerStep(ctx, CheckoutKey{store, a.Checkout, 1, 1}, false); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *purchaseRig) schedule(cycle int32) {
	t, ctx, db, contract := r.t, r.t.Context(), r.db, r.contract
	quote, now := r.quote, r.now
	var version int64
	if err := db.QueryRow(ctx, `SELECT version FROM commerce.purchase_contracts WHERE id=$1 AND status='active' AND block_reason=''`, contract).Scan(&version); err != nil {
		t.Fatal("activation", err)
	}
	if r.priv == nil {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		r.pub, r.priv = pub, priv
	}
	r.d.Admission = ledger.CheckoutAdmission{}
	r.d.Provider = PurchaseProviderAuthority(r.db, r.resolve, "")
	a := r.intent(fmt.Sprintf("recurring:%s:%d", contract, cycle))
	order := r.order
	a.Change = uuid.NewSHA1(contract, []byte(fmt.Sprintf("replenishment/%d", cycle)))
	signed, err := ledger.SignRenewal(r.priv, a, contract, cycle, version, 1, order, quote, now)
	if err != nil {
		t.Fatal(err)
	}
	r.exec(`INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,quote,checkout_id,order_id,intent,notice_quote,notice_at,notice_receipt) VALUES($1,$8,$7,$2,1,'pending',$3,$4,$5,$6,$3,now()-interval '80 hours','receipt')`, contract, version, quote, a.Checkout, order, signed, now, cycle)
	r.exec("UPDATE commerce.purchase_contracts SET next_due_at=$1 WHERE id=$2", now, contract)
	q := ledgerdb.New(db)
	rows, err := q.PurchaseDispatches(ctx, ledgerdb.PurchaseDispatchesParams{AfterDue: pgtype.Timestamptz{Time: time.Unix(0, 0), Valid: true}})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	r.a, r.row = a, rows[0]
}

func TestPurchaseDriverRetriesOnlyAfterDecline(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(fmt.Sprintf("closed=%t", closed), func(t *testing.T) {
			r := newPurchaseRig(t, true)
			r.enroll()
			r.schedule(2)
			db, store, ctx, contract := r.db, r.store, t.Context(), r.contract
			fixture, d, a, pub := r.fixture, r.d, r.a, r.pub
			var version int64
			if err := r.dispatch(); err != nil {
				t.Fatal("decline", err)
			}
			if err := db.QueryRow(ctx, "SELECT version FROM commerce.purchase_contracts WHERE id=$1 AND status='paused' AND block_reason='payment_declined'", contract).Scan(&version); err != nil {
				t.Fatal("missing decline", err)
			}
			d.Admission = ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{2}}
			d.JobsVerifyKey = pub
			d.Provider = PurchaseProviderAuthority(db, r.resolve, "pm_new")
			a.Attempt, a.Prepare, a.Change = 2, uuid.New(), uuid.New()
			var frozen FrozenCheckout
			if err := json.Unmarshal(a.Quote, &frozen); err != nil {
				t.Fatal(err)
			}
			frozen.Fingerprint = strings.Repeat("b", 64)
			frozen.TenderDigest = ledger.CheckoutTenderDigest("pm_new")
			a.Quote, _ = json.Marshal(frozen)
			if err := d.AdmitCheckout(ctx, a); err == nil {
				t.Fatal("ordinary shopper submission opened retry")
			}
			d.Retry = &ledger.PurchaseRetry{Contract: contract, Cycle: 2, Version: version, CustomerID: 11, Quote: ledger.RenewalQuote{Unit: 799, Total: 799, Currency: "USD"}}
			later := a
			frozen.Expires = frozen.Expires.Add(time.Minute)
			later.Quote, _ = json.Marshal(frozen)
			if err := d.AdmitCheckout(ctx, later); err == nil {
				t.Fatal("extended original validity")
			}
			if closed {
				r.exec("UPDATE commerce.orders SET order_state='cancelled',cancelled_at=now() WHERE id=$1", r.order)
				if err := d.AdmitCheckout(ctx, a); err == nil {
					t.Fatal("closed order reopened")
				}
				r.check("SELECT count(*)=1 AND bool_and(status='declined') FROM commerce.purchase_attempts WHERE cycle=2")
				if fixture.created != 2 || fixture.confirmed != 2 {
					t.Fatal("closed order retried")
				}
				return
			}
			if err := d.AdmitCheckout(ctx, a); err != nil {
				t.Fatal("retry admission", err)
			}
			for range 3 {
				if _, _, err := d.BuyerStep(ctx, CheckoutKey{store, a.Checkout, 1, 2}, false); err != nil {
					t.Fatal("second attempt", err)
				}
			}
			if err := d.AdmitCheckout(ctx, a); err == nil {
				t.Fatal("reopened paid order")
			}
			var count int
			if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.purchase_attempts a JOIN commerce.purchase_cycles y USING(contract_id,cycle)
 JOIN commerce.recurring_bindings b ON b.contract_id=y.contract_id AND b.authorization_version=y.authorization_version
 WHERE y.cycle=2 AND y.status='paid' AND y.order_id=$1 AND b.method_ref='pm_new'
 AND (a.attempt=1 AND a.status='declined' OR a.attempt=2 AND a.status='captured')`, r.order).Scan(&count); err != nil || count != 2 || fixture.confirmed != 3 {
				t.Fatal("incorrect retry receipts", err, count, fixture.confirmed)
			}
		})
	}
}

func TestPurchaseDriverActivatesThenRenewsOnce(t *testing.T) {
	r := pendingRenewal(t)
	db, store, ctx, contract := r.db, r.store, t.Context(), r.contract
	d, a, fixture, q := r.d, r.a, r.fixture, ledgerdb.New(db)
	var version int64
	if err := r.dispatch(); err == nil {
		t.Fatal("lost provider receipt classified as success")
	}
	r.exec("UPDATE commerce.purchase_cycles SET next_check_at=now() WHERE cycle=2 AND status='processing'")
	if err := q.EscalatePurchasePayments(ctx); err != nil {
		t.Fatal(err)
	}
	var delayed bool
	if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM commerce.purchase_events WHERE reason='payment_delayed')").Scan(&delayed); err != nil || !delayed {
		t.Fatal("missing delay alert", err)
	}
	service := d
	service.servicing = true
	for range 2 {
		if _, err := service.Step(ctx, CheckoutKey{store, a.Checkout, 1, 1}); err != nil {
			t.Fatal("read recovery", err)
		}
	}
	for range 2 {
		if err := r.dispatch(); err != nil {
			t.Fatal("renewal", err)
		}
	}
	var paid int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.purchase_cycles WHERE status='paid' AND next_check_at IS NOT NULL AND admitted_at IS NOT NULL`).Scan(&paid); err != nil || paid != 2 || fixture.created != 2 || fixture.confirmed != 2 {
		t.Fatal(err, paid, fixture.created, fixture.confirmed)
	}

	if err := db.QueryRow(ctx, "SELECT version FROM commerce.purchase_contracts WHERE id=$1 AND status='active' AND block_reason=''", contract).Scan(&version); err != nil {
		t.Fatal("renewal", err)
	}
	var receipt uuid.UUID
	if err := db.QueryRow(ctx, "SELECT id FROM commerce.payment_captures WHERE checkout_id=$1", a.Checkout).Scan(&receipt); err != nil {
		t.Fatal(err)
	}
	r.schedule(3)
	fixture.beforeConfirm = func() {
		if err := recordDisputes(ctx, q, ledgerdb.RecordCaptureDisputesParams{ID: receipt}, map[string]provider.DisputeState{"evidence": provider.DisputeOpen}); err != nil {
			t.Fatal("dispute", err)
		}
	}
	if err := r.dispatch(); err != nil || fixture.confirmed != 2 || fixture.beforeConfirm != nil || !fixture.cancelled {
		t.Fatal("dispute did not fence charge", err)
	}
	if err := db.QueryRow(ctx, "SELECT version FROM commerce.purchase_contracts WHERE id=$1 AND status='paused' AND block_reason='dispute'", contract).Scan(&version); err != nil {
		t.Fatal("dispute not visible", err)
	}
	if err := recordDisputes(ctx, q, ledgerdb.RecordCaptureDisputesParams{ID: receipt, Revision: 1, ObservationSeq: 1}, map[string]provider.DisputeState{"evidence": provider.DisputeOpen}); err != nil {
		t.Fatal("dispute replay", err)
	}
	r.check("SELECT count(*)=1 FROM commerce.purchase_events WHERE reason='dispute'")
	r.check("SELECT status='paid' FROM commerce.purchase_cycles WHERE cycle=2")
}
