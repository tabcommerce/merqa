package paymentledger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	ledger "tabcommerce.io/domain/payments"
	p "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
)

func closedCard(_ context.Context, target WindowTarget) (ClosedWindows, error) {
	return ClosedWindows{Target: target, Method: "card", RefundClosedAt: time.Unix(100, 0), DisputeClosedAt: time.Unix(200, 0)}, nil
}

func TestFinancialDrainAfterDowngrade(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000002))`); err != nil {
		t.Fatal(err)
	}
	assertDrain := func(want bool) {
		t.Helper()
		var got bool
		if err := db.QueryRow(ctx, `SELECT drained FROM commerce.payment_drain_status WHERE epoch=2`).Scan(&got); err != nil || got != want {
			t.Fatalf("drained=%t, want %t: %v", got, want, err)
		}
	}
	assertDrain(false) // Unknown window: even an otherwise settled capture cannot clear it.
	attest := func() {
		t.Helper()
		if err := ObserveCaptureWindows(ctx, db, r.Store, r.Receipt, closedCard); err != nil {
			t.Fatal(err)
		}
	}
	attest()
	assertDrain(true)
	// A verified dispute notification is still serviced, with no mirror rows.
	notice := ProviderNotice{Provider: "stripe", Mode: "test", Account: "acct_" + r.Store.String(), Payment: "pi_1", Dispute: "dp_old_order"}
	dispute := func(state p.DisputeState) {
		t.Helper()
		err := RequeryNotifiedDisputes(ctx, db, notice, func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
			return map[string]p.DisputeState{notice.Dispute: state}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	dispute(p.DisputeOpen)
	attest()
	assertDrain(false) // The dispute itself blocks even with fresh closure dates.
	dispute(p.DisputeCleared)
	assertDrain(false) // A decision from before the revision change is stale.
	attest()
	assertDrain(false) // Closure dates cannot attest the original Woo hold/release delivery.

	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	assertDrain(false)
	// Original provider dispatch already occurred; the verified event re-reads it.
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_refunds SET dispatch_started=true,refund_reference='re_closed' WHERE command_id=$1`, r.Command); err != nil {
		t.Fatal(err)
	}
	notice.Dispute, notice.Refund = "", "re_closed"
	err := RequeryNotifiedRefund(ctx, db, notice, func(context.Context, p.Merchant) (RefundProvider, error) {
		return noticeReader{read: func(_ p.Attempt, claim p.RefundClaim, ref string) (p.RefundObservation, error) {
			return p.RefundObservation{Reference: ref, State: p.RefundSucceeded, Amount: claim.Amount}, nil
		}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assertDrain(false)
	if err := ProjectRefund(ctx, db, r.Receipt, r.Command, "re_closed", 51, 73); err != nil {
		t.Fatal(err)
	}
	assertDrain(false) // Both the recheck and order.refunded still need delivery.
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE commerce.payment_outbox SET state='done',recheck_resolved=(topic='payment.recheck')`)
	assertDrain(false) // A status flag isn't a delivery receipt.
	exec(`INSERT INTO commerce.payment_outbox_receipts(event_id,consumer,digest) SELECT event_id,'payment_outbox',digest FROM commerce.payment_outbox WHERE topic='payment.recheck'`)
	assertDrain(false)
	exec(`INSERT INTO commerce.payment_outbox_receipts(event_id,consumer,digest) SELECT event_id,'payment_outbox',digest FROM commerce.payment_outbox WHERE topic='order.refunded'`)
	assertDrain(true)
	var got string
	if err := db.QueryRow(ctx, `SELECT state FROM commerce.payment_refund_history WHERE woo_refund_id=73`).Scan(&got); err != nil || got != "projected" {
		t.Fatalf("refund receipt unavailable: %q %v", got, err)
	}
	// Jobs owns the actual transition (TestFinancialDrainFencesUncommittedRefund).
	// Even after it completes, recording a late external return is still servicing, not admission.
	exec(`DELETE FROM store_exit`)
	r.Command, r.ExternalReference, r.Lines = uuid.New(), "external_after_drain", map[string]Allocation{"42": {Net: 100}}
	if b, err := ClaimRefund(ctx, db, r); err != nil || b.State != "confirmed" || b.PriorRefunded != 644 {
		t.Fatalf("late return lost original receipt: %+v %v", b, err)
	}
}

func TestCaptureWindowAuthorityBinding(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000002))`); err != nil {
		t.Fatal(err)
	}
	if err := ObserveCaptureWindows(ctx, db, r.Store, r.Receipt, nil); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("missing authority: %v", err)
	}
	for name, mutate := range map[string]func(*ClosedWindows){
		"method":             func(w *ClosedWindows) { w.Method = "ideal" },
		"account":            func(w *ClosedWindows) { w.Target.Account = "another" },
		"generation":         func(w *ClosedWindows) { w.Target.Generation++ },
		"payment":            func(w *ClosedWindows) { w.Target.Payment = "pi_other" },
		"refund still open":  func(w *ClosedWindows) { w.RefundClosedAt = time.Now().Add(time.Hour) },
		"dispute still open": func(w *ClosedWindows) { w.DisputeClosedAt = time.Now().Add(time.Hour) },
		"unknown dispute":    func(w *ClosedWindows) { w.DisputeClosedAt = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			err := ObserveCaptureWindows(ctx, db, r.Store, r.Receipt, func(ctx context.Context, target WindowTarget) (ClosedWindows, error) {
				w, _ := closedCard(ctx, target)
				mutate(&w)
				return w, nil
			})
			if !errors.Is(err, p.ErrUnknown) {
				t.Fatalf("accepted unrelated or incomplete evidence: %v", err)
			}
		})
	}
	err := ObserveCaptureWindows(ctx, db, r.Store, r.Receipt, func(ctx context.Context, target WindowTarget) (ClosedWindows, error) {
		if target.Store != r.Store.String() || target.Source != "woo-old:3" || target.Generation != 1 || target.Payment != "pi_1" || target.Amount.Minor != 1088 {
			t.Fatalf("window read did not use original capture: %+v", target)
		}
		// Separate session: the read spans resubscription and a second downgrade.
		if _, err := db.Exec(ctx, `DELETE FROM store_exit`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000004))`); err != nil {
			t.Fatal(err)
		}
		return closedCard(ctx, target)
	})
	if !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("stale epoch stamped new downgrade: %v", err)
	}
	var drained bool
	if err := db.QueryRow(ctx, `SELECT drained FROM commerce.payment_drain_status WHERE epoch=4`).Scan(&drained); err != nil || drained {
		t.Fatalf("stale or unknown windows could release store: %t %v", drained, err)
	}
	// The table refuses what the authorised query filters: no other writer can
	// turn an estimated deadline, another epoch or a stale decision into a closure.
	const stamp = `UPDATE commerce.payment_captures SET window_epoch=$1,window_revision=dispute_revision+$2,window_method='card',refund_closed_at=now()+$3::interval,dispute_closed_at=now()+$4::interval`
	for name, args := range map[string][]any{
		"estimated refund deadline":   {4, 0, "30 days", "0"},
		"estimated dispute deadline":  {4, 0, "0", "120 days"},
		"earlier epoch":               {2, 0, "0", "0"},
		"future epoch":                {5, 0, "0", "0"},
		"unobserved dispute revision": {4, 1, "0", "0"},
	} {
		var refused *pgconn.PgError
		if _, err := db.Exec(ctx, stamp, args...); !errors.As(err, &refused) || refused.Code != "23514" {
			t.Fatalf("%s recorded as closure evidence: %v", name, err)
		}
	}
	if _, err := db.Exec(ctx, stamp, 4, 0, "0", "0"); err != nil {
		t.Fatalf("current past observation refused: %v", err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM store_exit`); err != nil {
		t.Fatal(err)
	}
	var refused *pgconn.PgError
	if _, err := db.Exec(ctx, stamp, 5, 0, "0", "0"); !errors.As(err, &refused) || refused.Code != "23514" {
		t.Fatalf("closure evidence recorded outside a winding epoch: %v", err)
	}
}

// capturingGateway takes the money on Confirm and then loses the reply once.
type capturingGateway struct {
	ref                                 string
	captured, lost                      bool
	creates, confirms, lookups, cancels int
}

func (g *capturingGateway) Create(context.Context, p.Attempt, string) (string, error) {
	g.creates++
	return g.ref, nil
}

func (g *capturingGateway) Confirm(_ context.Context, _ p.Attempt, ref, _, _ string) error {
	g.confirms++
	if ref != g.ref {
		return p.ErrMismatch
	}
	g.captured = true
	if !g.lost {
		g.lost = true
		return context.DeadlineExceeded
	}
	return nil
}

func (g *capturingGateway) Lookup(_ context.Context, a p.Attempt, ref string) (p.Observation, error) {
	g.lookups++
	if ref != g.ref || !g.captured {
		return p.Observation{}, p.ErrMismatch
	}
	return p.Observation{Reference: ref, State: p.Captured, Amount: a.Amount}, nil
}

func (g *capturingGateway) Recover(_ context.Context, a p.Attempt) (p.Observation, error) {
	return g.Lookup(context.Background(), a, g.ref)
}

func (g *capturingGateway) Cancel(context.Context, p.Attempt, string, string) error {
	g.cancels++
	return p.ErrInvalid
}

// A capture whose reply never arrived is found by reading the original charge
// command at the provider. It is not charged again, and it is recorded once.
func TestCaptureWithLostResponseRecoversOnce(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	key, order := placedAttempt(t, db, 10*time.Minute)
	gateway := &capturingGateway{ref: "pi_" + uuid.NewString()}
	native := &nativeOrderStandIn{t: t, order: order}
	authority := CheckoutProviderAuthority(func(_ context.Context, m p.Merchant) (CheckoutProvider, error) {
		if m.Store != key.Store.String() || m.Account != "acct_one" {
			return nil, p.ErrUnauthorized
		}
		return gateway, nil
	}, "pm_test")
	type call struct {
		action  ledger.Operation
		command string
	}
	var calls []call
	d := CheckoutDriver{DB: db, Admission: ledger.CheckoutAdmission{Request: uuid.New(), Source: [32]byte{1}}, AdmissionExpires: time.Now().Add(time.Minute), Native: native.call,
		Provider: func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
			calls = append(calls, call{j.Work.Action, j.Work.Command.ID})
			return authority(ctx, j)
		}}
	if axes, err := d.Step(ctx, key); err != nil || axes.Stock != ledger.Reserved {
		t.Fatalf("prepare: %+v %v", axes, err)
	}
	axes, err := d.Step(ctx, key)
	if !errors.Is(err, context.DeadlineExceeded) || axes.Funds != ledger.Unpaid || !gateway.captured {
		t.Fatalf("lost capture reply: %+v %v", axes, err)
	}
	facts := func() (captures, paid, charges int) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.payment_captures WHERE checkout_id=$1 AND payment_reference=$2 AND captured_minor=799 AND woo_order_id=$3),
 (SELECT count(*) FROM commerce.payment_outbox WHERE topic='order.paid'),
 (SELECT count(*) FROM commerce.checkout_commands WHERE checkout_id=$1 AND operation='charge')`, key.Checkout, gateway.ref, order).Scan(&captures, &paid, &charges); err != nil {
			t.Fatal(err)
		}
		return
	}
	if captures, paid, charges := facts(); captures != 0 || paid != 0 || charges != 1 {
		t.Fatalf("an unanswered charge was recorded: %d captures, %d paid facts, %d charge commands", captures, paid, charges)
	}
	if axes, err = d.Step(ctx, key); err != nil || axes.Funds != ledger.Captured {
		t.Fatalf("recovery: %+v %v", axes, err)
	}
	if len(calls) != 2 || calls[0].action != ledger.Charge || calls[1].action != ledger.ProviderState || calls[1].command != calls[0].command {
		t.Fatalf("the lost charge was not looked up by its own command: %+v", calls)
	}
	for range 4 {
		if axes, err = d.Step(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if axes.Eligibility != ledger.Eligible || axes.Stock != ledger.Deducted {
		t.Fatalf("recovered capture did not settle: %+v", axes)
	}
	if captures, paid, charges := facts(); captures != 1 || paid != 1 || charges != 1 {
		t.Fatalf("%d captures, %d paid facts, %d charge commands, want one of each", captures, paid, charges)
	}
	if gateway.creates != 1 || gateway.confirms != 1 || gateway.cancels != 0 || len(calls) != 2 {
		t.Fatalf("provider saw %d creates, %d confirms, %d cancels in %d calls", gateway.creates, gateway.confirms, gateway.cancels, len(calls))
	}
	var completed bool
	if err := db.QueryRow(ctx, `SELECT state='completed' AND provider_receipt->>'Reference'=$2 FROM commerce.checkout_commands WHERE command_id=$1`, calls[0].command, gateway.ref).Scan(&completed); err != nil || !completed {
		t.Fatalf("charge command has no receipt of the capture: %v", err)
	}
}
