package paymentledger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

func TestReleasedCheckoutServicingFindsLateCapture(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		state, funds, operation := provider.Canceled, ledger.PaymentCancelled, ledger.Release
		if !cancelled {
			state, funds, operation = provider.Failed, ledger.Declined, ledger.SettleFailed
		}
		t.Run(string(operation), func(t *testing.T) {
			db := pgtest.Pool(t)
			ctx := t.Context()
			key, order := placedAttempt(t, db, 10*time.Minute)
			native := nativeOrderStandIn{t: t, order: order}
			const ref = "pi_released"
			d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: time.Now().Add(time.Minute), Native: native.call,
				Provider: func(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
					if j.Work.Action != ledger.Charge {
						return CheckoutObservation{}, errors.New("unexpected provider operation before release")
					}
					return CheckoutObservation{Command: j.Work.Command.ID, Funds: funds, Provider: &provider.Observation{Reference: ref, State: state, Amount: j.Payment.Amount}}, nil
				}}
			for range 3 {
				if _, err := d.Step(ctx, key); err != nil {
					t.Fatal(err)
				}
			}
			if len(native.ops) != 2 || native.ops[1] != operation {
				t.Fatal(native.ops)
			}
			if _, err := db.Exec(ctx, `UPDATE commerce.checkout_commands SET completed_at=now()-interval '2 minutes' WHERE operation=$1`, string(operation)); err != nil {
				t.Fatal(err)
			}
			// A browser retry cannot initiate a financial read of a released attempt.
			if a, err := d.Step(ctx, key); err != nil || a.Stock != ledger.Released {
				t.Fatal(a, err)
			}
			var readID string
			reads, settlements := 0, 0
			d.Provider = func(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
				reads++
				if j.Work.Action != ledger.ProviderState || j.Work.Command.Operation != ledger.ProviderState || j.Reference != ref || j.NativeOrder != order || j.Payment.Amount.Minor != 799 || j.Buyer {
					t.Error("late recheck lost its original payment or attempted a write")
					return CheckoutObservation{}, provider.ErrMismatch
				}
				if reads == 1 {
					readID = j.Work.Command.ID
					return CheckoutObservation{}, context.DeadlineExceeded
				}
				if j.Work.Command.ID != readID {
					t.Error("replaced uncertain lookup")
				}
				return CheckoutObservation{Command: readID, Funds: ledger.PaymentCaptured, Provider: &provider.Observation{Reference: ref, State: provider.Captured, Amount: j.Payment.Amount}}, nil
			}
			d.Native = func(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
				settlements++
				if j.Work.Action != ledger.SettlePaid || j.NativeVersion != 2 || j.Reference != ref {
					t.Error("unbound late settlement")
				}
				return CheckoutObservation{Command: j.Work.Command.ID, Order: order, Version: 3, Native: &ledger.Native{Stock: ledger.Shortfall, Woo: ledger.OnHold, Holds: ledger.StockShortfall | ledger.ManualReview}}, nil
			}
			scheduler := wake.New(30 * time.Millisecond)
			if err := d.RegisterServicing(scheduler); err != nil {
				t.Fatal(err)
			}
			run, cancel := context.WithTimeout(ctx, 3*time.Second)
			done := make(chan struct{})
			go func() { defer close(done); _ = scheduler.Run(run) }()
			defer func() { cancel(); <-done }()
			for {
				var ok bool
				err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.checkout_attempts a JOIN commerce.payment_captures p USING(checkout_id,quote_revision,attempt_id)
    WHERE a.funds='captured' AND a.stock='stock_shortfall' AND a.eligibility='shipping_blocked' AND p.payment_reference=$1 AND p.captured_minor=799
    AND p.woo_hold_reasons @> ARRAY['stock_shortfall','manual_review'])
    AND (SELECT count(*)=1 FROM commerce.payment_outbox WHERE topic='order.paid')`, ref).Scan(&ok)
				if err != nil {
					t.Fatal(err)
				}
				if ok {
					break
				}
				select {
				case <-run.Done():
					t.Fatal("servicing never recorded the late capture and both holds")
				case <-time.After(15 * time.Millisecond):
				}
			}
			cancel()
			<-done
			if a, err := d.Step(ctx, key); err != nil || a.Eligibility != ledger.Blocked || reads != 2 || settlements != 1 {
				t.Fatal(a, reads, settlements, err)
			}
		})
	}
}

func TestReleasedCheckoutReadSchedule(t *testing.T) {
	db := pgtest.Pool(t)
	key, order := placedAttempt(t, db, 10*time.Minute)
	ctx := t.Context()
	native := nativeOrderStandIn{t: t, order: order}
	d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: time.Now().Add(time.Minute), Native: native.call,
		Provider: func(_ context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
			if j.Work.Action != ledger.Charge && j.Work.Action != ledger.ProviderState {
				t.Fatal("unexpected write", j.Work.Action)
			}
			return CheckoutObservation{Command: j.Work.Command.ID, Funds: ledger.PaymentCancelled, Provider: &provider.Observation{Reference: "pi_cancelled", State: provider.Canceled, Amount: j.Payment.Amount}}, nil
		}}
	for range 3 {
		if _, err := d.Step(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	d.servicing = true
	due := func(want int) {
		t.Helper()
		rows, err := ledgerdb.New(db).DueCheckoutService(ctx, ledgerdb.DueCheckoutServiceParams{})
		if err != nil || len(rows) != want {
			t.Fatalf("expected %d due attempts, got %d: %v", want, len(rows), err)
		}
		if want > 0 {
			d.serviceVersion = rows[0].Version
		}
	}
	age := func(delta string) {
		t.Helper()
		if _, err := db.Exec(ctx, `UPDATE commerce.checkout_commands SET completed_at=completed_at-$1::interval WHERE operation IN ('release','provider_state')`, delta); err != nil {
			t.Fatal(err)
		}
	}
	due(0)
	for _, elapsed := range []string{"2 minutes", "1 hour", "1 day", "6 days"} {
		age(elapsed)
		due(1)
		if a, err := d.Step(ctx, key); err != nil || a.Funds != ledger.Cancelled || a.Stock != ledger.Released {
			t.Fatal(a, err)
		}
		if _, err := d.Step(ctx, key); err != nil {
			t.Fatal(err)
		}
		due(0)
	}
	age("1 day")
	due(0)
	// A previously unobserved release is due only while the original
	// credential can service it and the release is within the lookback.
	if _, err := db.Exec(ctx, `UPDATE commerce.checkout_commands SET completed_at=now()-interval '10 days' WHERE operation='provider_state'`); err != nil {
		t.Fatal(err)
	}
	due(0)
	age("-1 day")
	due(1)
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked',checkout_selection='disabled'`); err != nil {
		t.Fatal(err)
	}
	due(0)
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.checkout_commands WHERE operation='provider_state'`).Scan(&count); err != nil || count != 4 {
		t.Fatal(count, err)
	}
}

type releasedWallet struct{ checkoutWallet }

func (releasedWallet) CheckoutOrder(_ context.Context, a provider.Attempt, ref string) (provider.Observation, error) {
	return provider.Observation{State: provider.WalletApproved, Amount: a.Amount, Reference: ref}, nil
}

func TestReleasedWalletApprovalDoesNotReopenCapture(t *testing.T) {
	j := CheckoutDispatch{Reference: "ORDER", Work: ledger.Work{Action: ledger.ProviderState, Command: ledger.Command{Operation: ledger.ProviderState, ID: "read"}}}
	j.Payment.Provider = "paypal"
	j.releasedWallet = true
	out, err := walletCheckout(t.Context(), j, releasedWallet{}, j.Reference)
	if err != nil || out.Funds != ledger.PaymentCancelled {
		t.Fatalf("abandoned approval reopened: %+v %v", out, err)
	}
}
