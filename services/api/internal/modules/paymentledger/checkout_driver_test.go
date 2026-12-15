package paymentledger

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"tabcommerce.io/api/testdata/checkoutgrant"
	"tabcommerce.io/api/testdata/nativeorder"

	"context"

	"github.com/google/uuid"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
)

func TestDriverResumesOriginalPrepareBeforeChargeAndSettlesOnce(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	reference := "pi_" + uuid.NewString()
	now := time.Now().UTC().Truncate(time.Microsecond)
	checkout, order := nativeorder.Place(t, db, store, "USD", "7.99")
	a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 4, Inventory: json.RawMessage(`{"owners":[45,90]}`), Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "acct_one", ConnectionGeneration: 3}
	checkoutgrant.Select(t, db, &a)
	a.Quote, _ = json.Marshal(FrozenCheckout{Quote: checkoutwire.PrepareQuote{PaymentMethod: "merqa_stripe", Items: []checkoutwire.PrepareItem{{Product: 17, Quantity: 1, Total: "7.99"}}, Currency: "USD", Totals: map[string]string{"total": "7.99"}}, Fingerprint: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Minor: 799, Scale: 2, Issued: now, Expires: now.Add(time.Minute * 10)})
	if err := BeginCheckout(t.Context(), db, a); err != nil {
		t.Fatal(err)
	}
	key := CheckoutKey{store, checkout, 1, 1}
	calls := map[ledger.Operation]int{}
	check := func(j CheckoutDispatch) {
		calls[j.Work.Action]++
		// A second DB connection can acquire the same row while external I/O runs.
		if _, err := db.Exec(t.Context(), `SELECT version FROM commerce.checkout_attempts FOR UPDATE NOWAIT`); err != nil {
			t.Fatal(err)
		}
	}
	d := CheckoutDriver{Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: now.Add(time.Minute), DB: db, Native: func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		check(j)
		switch j.Work.Action {
		case ledger.Prepare:
			return CheckoutObservation{}, context.DeadlineExceeded
		case ledger.WooState:
			if j.Work.Command.ID != a.Prepare.String() {
				t.Fatal("lost original native identity")
			}
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: 1, LineIDs: checkoutwire.CheckoutLineIDs{Items: []int64{527}}, Native: &ledger.Native{Stock: ledger.Reserved, Woo: ledger.Pending, RenewAt: now.Add(8 * time.Minute), Until: now.Add(10 * time.Minute)}}, nil
		case ledger.SettlePaid:
			if j.Reference != reference || j.NativeOrder != order || j.NativeVersion != 1 {
				t.Fatalf("unbound settlement %+v", j)
			}
			return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: 2, Native: &ledger.Native{Stock: ledger.Deducted, Woo: ledger.Paid, PaidMarker: true}}, nil
		}
		t.Fatalf("unexpected native %s", j.Work.Action)
		return CheckoutObservation{}, nil
	}, Provider: func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		check(j)
		if j.Work.Action != ledger.Charge || j.NativeOrder != order || j.Payment.Amount.Minor != 799 {
			t.Fatal("unexpected charge")
		}
		return CheckoutObservation{Command: j.Work.Command.ID, Funds: ledger.PaymentCaptured, Provider: &provider.Observation{Reference: reference, State: provider.Captured, Amount: j.Payment.Amount}}, nil
	}}
	if _, err := d.Step(t.Context(), key); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		axes, err := d.Step(t.Context(), key)
		if err != nil {
			t.Fatal(i, err)
		}
		if i >= 2 && axes.Eligibility != ledger.Eligible {
			t.Fatalf("wrong projection %+v", axes)
		}
	}
	if len(calls) != 4 || calls[ledger.Prepare] != 1 || calls[ledger.Charge] != 1 || calls[ledger.SettlePaid] != 1 {
		t.Fatal(calls)
	}
	var n int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.checkout_commands WHERE state='completed'`).Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.payment_outbox WHERE topic IN ('order.created','order.paid')`).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	var amount, version int64
	if err := db.QueryRow(t.Context(), `SELECT captured_minor,order_version FROM commerce.payment_captures WHERE woo_order_id=$1`, order).Scan(&amount, &version); err != nil || amount != 799 || version != 2 {
		t.Fatal(amount, version, err)
	}
}

func TestExpiredSubmissionCanOnlyReconcileIdenticalExistingIntent(t *testing.T) {
	db := pgtest.Pool(t)
	now := time.Now().UTC().Truncate(time.Second)
	store := pgtest.Store(t, db)
	checkout, _ := nativeorder.Place(t, db, store, "USD", "7.99")
	a := CheckoutIntent{Store: store, Checkout: checkout, Revision: 1, Attempt: 1, Source: "original", Generation: 1, Inventory: json.RawMessage(`{}`), Change: uuid.New(), Prepare: uuid.New(), AbandonAt: now.Add(time.Hour), Provider: "stripe", Mode: "test", Merchant: "acct_one", ConnectionGeneration: 1}
	a.Quote, _ = json.Marshal(FrozenCheckout{Quote: checkoutwire.PrepareQuote{PaymentMethod: "merqa_stripe", Items: []checkoutwire.PrepareItem{{Product: 17, Quantity: 1, Total: "7.99"}}, Currency: "USD", Totals: map[string]string{"total": "7.99"}}, Fingerprint: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Minor: 799, Scale: 2, Issued: now.Add(-11 * time.Minute), Expires: now.Add(-time.Minute)})
	if err := (CheckoutDriver{DB: db}).AdmitCheckout(t.Context(), a); !errors.Is(err, ErrCheckoutConflict) {
		t.Fatal("expired new quote", err)
	}
	if err := BeginCheckout(t.Context(), db, a); err != nil {
		t.Fatal(err)
	}
	if err := (CheckoutDriver{DB: db}).AdmitCheckout(t.Context(), a); err != nil {
		t.Fatal("original recovery refused", err)
	}
	noIO := func(context.Context, CheckoutDispatch) (CheckoutObservation, error) {
		t.Fatal("expired uncharged intent performed I/O")
		return CheckoutObservation{}, nil
	}
	d := CheckoutDriver{DB: db, Native: noIO, Provider: noIO, servicing: true}
	axes, err := d.Step(t.Context(), CheckoutKey{a.Store, a.Checkout, a.Revision, a.Attempt})
	if err != nil || axes.Funds != ledger.Cancelled {
		t.Fatalf("unattended expiry: %+v %v", axes, err)
	}
	var commands int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.checkout_commands WHERE operation='cancel' AND state='completed'`).Scan(&commands); err != nil || commands != 1 {
		t.Fatal(commands, err)
	}
	a.Change = uuid.New()
	if err := (CheckoutDriver{DB: db}).AdmitCheckout(t.Context(), a); !errors.Is(err, ErrCheckoutConflict) {
		t.Fatal("changed expired intent", err)
	}
}

func TestPrepareRefusesFractionalMinorUnitTax(t *testing.T) {
	frozen := FrozenCheckout{Minor: 1341, Scale: 2, Quote: checkoutwire.PrepareQuote{
		Items:    []checkoutwire.PrepareItem{{Quantity: 1, Total: "12.34"}},
		Shipping: []checkoutwire.PrepareShipping{{Total: "0.99", Taxes: []checkoutwire.PrepareAmount{{Rate: 1, Amount: "0.0792"}}}},
	}}
	if _, err := checkoutAllocationAmounts(frozen); !errors.Is(err, ErrCheckoutConflict) {
		t.Fatalf("unrepresentable shipping tax admitted: %v", err)
	}
	frozen.Quote.Shipping[0].Taxes[0].Amount = "0.08"
	if _, err := checkoutAllocationAmounts(frozen); err != nil {
		t.Fatalf("exact currency units refused: %v", err)
	}
}

// While the driver waits for the provider or for the native order, it holds no
// transaction: another session can lock the attempt and its commands at once,
// and the driver's own pool has every connection back.
func TestProviderIsNeverCalledInsideATransaction(t *testing.T) {
	db := pgtest.Pool(t)
	other := pgtest.Pool(t)
	ctx := t.Context()
	key, order := placedAttempt(t, db, 10*time.Minute)
	waited := map[ledger.Operation]int{}
	free := func(j CheckoutDispatch) {
		t.Helper()
		waited[j.Work.Action]++
		if held := db.Stat().AcquiredConns(); held != 0 {
			t.Errorf("%s: the driver holds %d connections during the call", j.Work.Action, held)
		}
		tx, err := other.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		var version int64
		if err := tx.QueryRow(ctx, `SELECT version FROM commerce.checkout_attempts WHERE checkout_id=$1 FOR UPDATE NOWAIT`, key.Checkout).Scan(&version); err != nil {
			t.Errorf("%s: attempt row is held during the call: %v", j.Work.Action, err)
			return
		}
		if _, err := tx.Exec(ctx, `SELECT FROM commerce.checkout_commands WHERE checkout_id=$1 FOR UPDATE NOWAIT`, key.Checkout); err != nil {
			t.Errorf("%s: command journal is held during the call: %v", j.Work.Action, err)
		}
	}
	native := &nativeOrderStandIn{t: t, order: order, renewDue: true, lose: map[ledger.Operation]bool{ledger.SettlePaid: true}, inside: free}
	lost := false
	d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: time.Now().Add(time.Minute), Native: native.call,
		Provider: func(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
			free(j)
			if !lost {
				lost = true
				return CheckoutObservation{}, context.DeadlineExceeded
			}
			return CheckoutObservation{Command: j.Work.Command.ID, Funds: ledger.PaymentCaptured, Provider: &provider.Observation{Reference: "pi_" + j.Work.Command.ID, State: provider.Captured, Amount: j.Payment.Amount}}, nil
		}}
	var axes ledger.Axes
	for range 10 {
		var err error
		if axes, err = d.Step(ctx, key); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, errNativeReplyLost) {
			t.Fatal(err)
		}
	}
	if axes.Eligibility != ledger.Eligible {
		t.Fatalf("attempt did not settle: %+v", axes)
	}
	for _, action := range []ledger.Operation{ledger.Prepare, ledger.Renew, ledger.Charge, ledger.ProviderState, ledger.SettlePaid, ledger.WooState} {
		if waited[action] != 1 {
			t.Errorf("%s waited on %d times, want once: %v", action, waited[action], waited)
		}
	}
}
