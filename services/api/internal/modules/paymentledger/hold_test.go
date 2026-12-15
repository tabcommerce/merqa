package paymentledger

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/testdata/nativeorder"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	p "tabcommerce.io/platform/payments"
)

func TestDisputeHoldAndConfirmedRefundShareOriginalVersion(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET currency_scale=2,order_version=7`); err != nil {
		t.Fatal(err)
	}
	nativeorder.At(t, db, r.Store, 51, 7)
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	decide := func(state p.DisputeState) uuid.UUID {
		t.Helper()
		n := ProviderNotice{Provider: "stripe", Mode: "test", Account: "acct_" + r.Store.String(), Payment: "pi_1", Dispute: "dp_one"}
		err := RequeryNotifiedDisputes(ctx, db, n, func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
			return map[string]p.DisputeState{"dp_one": state}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var event uuid.UUID
		if err = db.QueryRow(ctx, `SELECT event_id FROM commerce.payment_outbox WHERE hold_receipt=$1 AND hold_required=$2`, r.Receipt, state != p.DisputeCleared).Scan(&event); err != nil {
			t.Fatal(err)
		}
		return event
	}
	wake := func(event uuid.UUID, witness *checkoutwire.HoldWitness) error {
		t.Helper()
		var digest string
		last := uuid.NewString()
		if err := db.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',due_at=now()+interval '1 minute',job_id=1,wake_hash=sha256(convert_to($2,'UTF8')) WHERE event_id=$1 RETURNING digest`, event, last).Scan(&digest); err != nil {
			t.Fatal(err)
		}
		err := RecheckHold(ctx, db, r.Store, event, digest, last, witness)
		if _, e := db.Exec(ctx, `UPDATE commerce.payment_outbox SET state=CASE WHEN recheck_resolved THEN 'done' ELSE 'ready' END WHERE event_id=$1`, event); e != nil {
			t.Fatal(e)
		}
		return err
	}
	add := decide(p.DisputeOpen)
	if err := wake(add, nil); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("unwitnessed hold: %v", err)
	}
	var version int64
	if err := db.QueryRow(ctx, `SELECT hold_version FROM commerce.payment_outbox WHERE event_id=$1`, add).Scan(&version); err != nil || version != 7 {
		t.Fatalf("pending provider refund blocked native hold: %d, %v", version, err)
	}
	remove := decide(p.DisputeCleared)
	if err := wake(remove, nil); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("overlapping release: %v", err)
	}
	bad := &checkoutwire.HoldWitness{Command: add.String(), Order: 51, Version: 8, ObservedVersion: 8, Reasons: []string{"manual_review"}}
	if err := wake(add, bad); err == nil {
		t.Fatal("accepted missing dispute reason")
	}
	bad.Reasons = []string{"dispute", "manual_review"}
	nativeorder.At(t, db, r.Store, 51, 8) // Jobs wrote the hold.
	if err := wake(add, bad); err != nil {
		t.Fatal(err)
	}
	if err := wake(remove, nil); !errors.Is(err, p.ErrUnknown) {
		t.Fatal(err)
	}
	if err := ObserveRefund(ctx, db, r.Store, r.Receipt, r.Command, p.RefundObservation{State: p.RefundSucceeded, Reference: "re_1", Amount: p.Money{Minor: 644, Currency: "USD"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT hold_version FROM commerce.payment_outbox WHERE event_id=$1`, remove).Scan(&version); err != nil || version != 8 {
		t.Fatalf("release not given the order's version after the hold: %d, %v", version, err)
	}
	nativeorder.At(t, db, r.Store, 51, 11) // Jobs released the hold; other writes followed.
	if err := wake(remove, &checkoutwire.HoldWitness{Command: remove.String(), Order: 51, Version: 9, ObservedVersion: 11, Reasons: []string{"manual_review"}}); err != nil {
		t.Fatal(err)
	}
	var intact bool
	if err := db.QueryRow(ctx, `SELECT order_version=11 AND woo_hold_reasons=ARRAY['manual_review'] FROM commerce.payment_captures WHERE id=$1`, r.Receipt).Scan(&intact); err != nil || !intact {
		t.Fatalf("lost concurrent reason: %v", err)
	}
	var event uuid.UUID
	var digest string
	key := uuid.NewString()
	if err := db.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',job_id=2,due_at=now()+interval '1 minute',wake_hash=sha256(convert_to($2,'UTF8')) WHERE business_key=$1 RETURNING event_id,digest`, "refund:"+r.Command.String(), key).Scan(&event, &digest); err != nil {
		t.Fatal(err)
	}
	if err := RecheckRefund(ctx, db, r.Store, event, digest, key, nil, nil); err == nil {
		t.Fatal("refund completed without the native order")
	}
	if err := db.QueryRow(ctx, `SELECT expected_version FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&version); err != nil || version != 11 {
		t.Fatalf("refund version %d, %v", version, err)
	}
}

func TestReopenedDisputeFencesReservedNativeRelease(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	nativeorder.At(t, db, r.Store, 51, 7)
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET currency_scale=2,order_version=7,disputes='{"d":"open"}',dispute_revision=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET disputes='{"d":"cleared"}',dispute_revision=2`); err != nil {
		t.Fatal(err)
	}
	var event uuid.UUID
	var digest string
	wake := uuid.NewString()
	if err := db.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',job_id=1,due_at=now()+interval '1 minute',hold_version=7,wake_hash=sha256(convert_to($1,'UTF8')) WHERE NOT hold_required RETURNING event_id,digest`, wake).Scan(&event, &digest); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET disputes='{"d":"open"}',dispute_revision=3`); err != nil {
		t.Fatal(err)
	}
	permit, err := AuthorizeHoldWrite(ctx, db, r.Store, event, digest, wake)
	if err != nil || permit.Policy != "retain_dispute" || permit.Wake == wake {
		t.Fatalf("stale remove permit: %+v %v", permit.Policy, err)
	}
	if _, err := AuthorizeHoldWrite(ctx, db, r.Store, event, digest, wake); !errors.Is(err, ErrWakeDenied) {
		t.Fatalf("reused wake: %v", err)
	}
	if err := RecheckHold(ctx, db, r.Store, event, digest, permit.Wake, &checkoutwire.HoldWitness{Command: event.String(), Order: 51, Version: 8, ObservedVersion: 8, Reasons: []string{"dispute", "manual_review"}, Retained: true}); err != nil {
		t.Fatal(err)
	}
	var safe bool
	if err := db.QueryRow(ctx, `SELECT order_version=8 AND woo_hold_reasons=ARRAY['dispute','manual_review'] AND disputes='{"d":"open"}' FROM commerce.payment_captures`).Scan(&safe); err != nil || !safe {
		t.Fatalf("obsolete release removed a hold: %v", err)
	}
}

// A dispute hold is written against the native order's own version: the one it
// has when Jobs is woken, taken again if the order moved before the write. The
// wake that authorizes the write is spent by it, and Jobs' witness of the
// written hold is recorded once.
func TestHoldUsesNativeVersion(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	nativeorder.At(t, db, r.Store, 51, 3)
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET currency_scale=2,order_version=3,disputes='{"dp_one":"open"}',dispute_revision=1 WHERE id=$1`, r.Receipt); err != nil {
		t.Fatal(err)
	}
	var event uuid.UUID
	var digest string
	if err := db.QueryRow(ctx, `SELECT event_id,digest FROM commerce.payment_outbox WHERE hold_receipt=$1 AND hold_required`, r.Receipt).Scan(&event, &digest); err != nil {
		t.Fatal(err)
	}
	lease := func() string {
		t.Helper()
		secret := uuid.NewString()
		if _, err := db.Exec(ctx, `UPDATE commerce.payment_outbox SET state='working',due_at=now()+interval '1 minute',job_id=1,wake_hash=sha256(convert_to($2,'UTF8')) WHERE event_id=$1`, event, secret); err != nil {
			t.Fatal(err)
		}
		return secret
	}
	type facts struct {
		Hold, Receipt int64
		Reasons       string
		Resolved      bool
	}
	read := func() (f facts) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT coalesce(o.hold_version,0),c.order_version,coalesce(array_to_string(c.woo_hold_reasons,','),''),o.recheck_resolved
 FROM commerce.payment_outbox o JOIN commerce.payment_captures c ON c.id=o.hold_receipt WHERE o.event_id=$1`, event).Scan(&f.Hold, &f.Receipt, &f.Reasons, &f.Resolved); err != nil {
			t.Fatal(err)
		}
		return f
	}
	if _, err := AuthorizeHoldWrite(ctx, db, r.Store, event, digest, lease()); !errors.Is(err, ErrWakeDenied) {
		t.Fatalf("hold write authorized before it had the order's version: %v", err)
	}
	if err := RecheckHold(ctx, db, r.Store, event, digest, lease(), nil); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("unwitnessed hold: %v", err)
	}
	if got := read(); got != (facts{Hold: 3, Receipt: 3}) {
		t.Fatalf("hold did not take the order's version: %+v", got)
	}
	// Another write moves the order before Jobs gets to the hold.
	nativeorder.At(t, db, r.Store, 51, 5)
	if err := RecheckHold(ctx, db, r.Store, event, digest, lease(), nil); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("unwitnessed hold: %v", err)
	}
	if got := read(); got != (facts{Hold: 5, Receipt: 3}) {
		t.Fatalf("hold kept a version the order has left: %+v", got)
	}
	wake := lease()
	permit, err := AuthorizeHoldWrite(ctx, db, r.Store, event, digest, wake)
	if err != nil || permit.Policy != "post_original" || permit.Wake == "" || permit.Wake == wake {
		t.Fatalf("hold write permit %+v: %v", permit, err)
	}
	if _, err := AuthorizeHoldWrite(ctx, db, r.Store, event, digest, wake); !errors.Is(err, ErrWakeDenied) {
		t.Fatalf("spent wake authorized a second write: %v", err)
	}
	// Jobs writes the hold at 5; the order is at 6 afterwards.
	nativeorder.At(t, db, r.Store, 51, 6)
	witness := &checkoutwire.HoldWitness{Command: event.String(), Order: 51, Version: 6, ObservedVersion: 6, Reasons: []string{"dispute"}}
	if err := RecheckHold(ctx, db, r.Store, event, digest, wake, witness); !errors.Is(err, ErrWakeDenied) {
		t.Fatalf("witness accepted on the wake the permit replaced: %v", err)
	}
	if err := RecheckHold(ctx, db, r.Store, event, digest, permit.Wake, witness); err != nil {
		t.Fatal(err)
	}
	after := facts{Hold: 5, Receipt: 6, Reasons: "dispute", Resolved: true}
	if got := read(); got != after {
		t.Fatalf("witnessed hold: %+v, want %+v", got, after)
	}
	// Jobs delivers the witness again: on the spent wake, then on a new lease
	// with a later version and other reasons. The attested hold stays as it is.
	if err := RecheckHold(ctx, db, r.Store, event, digest, permit.Wake, witness); !errors.Is(err, ErrWakeDenied) {
		t.Fatalf("replayed witness: %v", err)
	}
	witness.Version, witness.ObservedVersion, witness.Reasons = 9, 9, []string{"dispute", "manual_review"}
	if err := RecheckHold(ctx, db, r.Store, event, digest, lease(), witness); !errors.Is(err, ErrWakeDenied) {
		t.Fatalf("witness for an attested hold: %v", err)
	}
	if got := read(); got != after {
		t.Fatalf("replayed witness changed the ledger: %+v, want %+v", got, after)
	}
}
