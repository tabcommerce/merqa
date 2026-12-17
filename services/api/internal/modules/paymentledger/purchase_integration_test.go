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
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/api/testdata/checkoutgrant"
	"tabcommerce.io/api/testdata/nativeorder"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
)

type stripePurchaseFixture struct {
	test                 *testing.T
	binding, future, ref string
	created, confirmed   int
	captured, cancelled  bool
	retry, declined      bool
	beforeConfirm        func()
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
	case "/v1/payment_methods/pm_first":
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
			want := "pm_first"
			if f.retry && f.created == 3 {
				want = "pm_new"
			}
			if r.PostFormValue("payment_method") != want || (r.PostFormValue("off_session") == "true") != (f.future == "") {
				f.test.Fatal("wrong card or mode")
			}
			f.captured = true
			if f.created == 2 && f.retry {
				f.captured = false
				f.declined = true
			} else if f.created == 2 {
				return nil, io.ErrUnexpectedEOF
			}
		} else if f.beforeConfirm != nil && !f.captured {
			f.beforeConfirm()
			f.beforeConfirm = nil
		}
		status, received, method := "requires_payment_method", 0, ""
		if f.cancelled {
			status = "canceled"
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

func TestPurchaseDriverActivatesThenRenewsOnce(t *testing.T) {
	exercisePurchaseDriver(t, false)
}
func TestPurchaseDriverRetriesOnlyAfterDecline(t *testing.T) {
	exercisePurchaseDriver(t, true)
}
func exercisePurchaseDriver(t *testing.T, retry bool) {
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
	var order int64
	intent := func(tender string) CheckoutIntent {
		var checkout string
		checkout, order = nativeorder.Place(t, db, store, "USD", "7.99")
		a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 1, Provider: "stripe", Mode: "test", Merchant: "acct_one", ConnectionGeneration: 3, Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour)}
		checkoutgrant.Select(t, db, &a)
		a.Inventory, _ = json.Marshal(map[string]int64{"Order": order})
		a.Quote, _ = json.Marshal(FrozenCheckout{Quote: checkoutwire.PrepareQuote{PaymentMethod: "merqa_stripe", Items: []checkoutwire.PrepareItem{{Product: 17, Quantity: 1, Total: "7.99"}}, Currency: "USD", Totals: map[string]string{"total": "7.99"}}, Fingerprint: strings.Repeat("a", 64), Minor: 799, Scale: 2, TenderDigest: ledger.CheckoutTenderDigest(tender), Issued: now, Expires: expiry})
		return a
	}
	a := intent("pm_first")
	exec(`INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,quote,checkout_id,order_id) VALUES($1,1,now(),1,1,'pending',$2,$3,$4)`, contract, quote, a.Checkout, order)
	fixture := &stripePurchaseFixture{test: t, retry: retry}
	resolve := func(ctx context.Context, m provider.Merchant) (CheckoutProvider, error) {
		return provider.NewStripeRestricted(ctx, m, "rk_test_fixture", fixture)
	}
	d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: expiry, Provider: PurchaseProviderAuthority(db, resolve, "pm_first"), Native: func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		switch j.Work.Action {
		case ledger.Prepare:
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: j.NativeVersion + 1, LineIDs: checkoutwire.CheckoutLineIDs{Items: []int64{order}}, Native: &ledger.Native{Stock: ledger.Reserved, Woo: ledger.Pending, RenewAt: expiry.Add(-time.Minute), Until: expiry}}, nil
		case ledger.SettleFailed:
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: j.NativeVersion + 1, Native: &ledger.Native{Stock: ledger.Released, Woo: ledger.WooFailed}}, nil
		case ledger.Release:
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: 2, Native: &ledger.Native{Stock: ledger.Released, Woo: ledger.WooCancelled}}, nil
		case ledger.SettlePaid:
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: j.NativeVersion + 1, Native: &ledger.Native{Stock: ledger.Deducted, Woo: ledger.Paid, PaidMarker: true}}, nil
		default:
			t.Fatalf("unexpected native action %s", j.Work.Action)
			return CheckoutObservation{}, ErrCheckoutConflict
		}
	}}
	if err := d.AdmitCheckout(ctx, a); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, _, err := d.BuyerStep(ctx, CheckoutKey{store, a.Checkout, 1, 1}, false); err != nil {
			t.Fatal(err)
		}
	}
	var version int64
	if err := db.QueryRow(ctx, `SELECT version FROM commerce.purchase_contracts WHERE id=$1 AND status='active' AND block_reason=''`, contract).Scan(&version); err != nil {
		t.Fatal("activation", err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	d.Admission = ledger.CheckoutAdmission{}
	d.Provider = PurchaseProviderAuthority(db, resolve, "")
	a = intent("recurring:" + contract.String() + ":2")
	a.Change = uuid.NewSHA1(contract, []byte("replenishment/2"))
	signed, err := ledger.SignRenewal(priv, a, contract, 2, version, 1, order, quote, now)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,quote,checkout_id,order_id,intent,notice_quote,notice_at,notice_receipt) VALUES($1,2,$7,$2,1,'pending',$3,$4,$5,$6,$3,now()-interval '80 hours','receipt')`, contract, version, quote, a.Checkout, order, signed, now)
	exec("UPDATE commerce.purchase_contracts SET next_due_at=$1 WHERE id=$2", now, contract)
	q := ledgerdb.New(db)
	rows, err := q.PurchaseDispatches(ctx, ledgerdb.PurchaseDispatchesParams{AfterDue: pgtype.Timestamptz{Time: time.Unix(0, 0), Valid: true}})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	if retry {
		if err := d.dispatchRenewal(ctx, pub, rows[0]); err != nil {
			t.Fatal("decline", err)
		}
		if err := db.QueryRow(ctx, "SELECT version FROM commerce.purchase_contracts WHERE id=$1 AND status='paused' AND block_reason='payment_declined'", contract).Scan(&version); err != nil {
			t.Fatal("missing decline", err)
		}
		d.Admission = ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{2}}
		d.JobsVerifyKey = pub
		d.Provider = PurchaseProviderAuthority(db, resolve, "pm_new")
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
 AND (a.attempt=1 AND a.status='declined' OR a.attempt=2 AND a.status='captured')`, order).Scan(&count); err != nil || count != 2 || fixture.confirmed != 3 {
			t.Fatal("incorrect retry receipts", err, count, fixture.confirmed)
		}
		return
	}
	if err := d.dispatchRenewal(ctx, pub, rows[0]); err == nil {
		t.Fatal("lost provider receipt classified as success")
	}
	exec("UPDATE commerce.purchase_cycles SET next_check_at=now() WHERE cycle=2 AND status='processing'")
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
		if err := d.dispatchRenewal(ctx, pub, rows[0]); err != nil {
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
	a = intent("recurring:" + contract.String() + ":3")
	a.Change = uuid.NewSHA1(contract, []byte("replenishment/3"))
	signed, err = ledger.SignRenewal(priv, a, contract, 3, version, 1, order, quote, now)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,quote,checkout_id,order_id,intent,notice_quote,notice_at,notice_receipt) VALUES($1,3,$7,$2,1,'pending',$3,$4,$5,$6,$3,now()-interval '80 hours','receipt')`, contract, version, quote, a.Checkout, order, signed, now)
	rows, err = q.PurchaseDispatches(ctx, ledgerdb.PurchaseDispatchesParams{AfterDue: pgtype.Timestamptz{Time: time.Unix(0, 0), Valid: true}})
	if err != nil || len(rows) != 1 {
		t.Fatal(err, len(rows))
	}
	fixture.beforeConfirm = func() {
		if err := recordDisputes(ctx, q, ledgerdb.RecordCaptureDisputesParams{ID: receipt}, map[string]provider.DisputeState{"evidence": provider.DisputeOpen}); err != nil {
			t.Fatal("dispute", err)
		}
	}
	if err := d.dispatchRenewal(ctx, pub, rows[0]); err != nil || fixture.confirmed != 2 || fixture.beforeConfirm != nil || !fixture.cancelled {
		t.Fatal("dispute did not fence charge", err)
	}
	if err := db.QueryRow(ctx, "SELECT version FROM commerce.purchase_contracts WHERE id=$1 AND status='paused' AND block_reason='dispute'", contract).Scan(&version); err != nil {
		t.Fatal("dispute not visible", err)
	}
}
