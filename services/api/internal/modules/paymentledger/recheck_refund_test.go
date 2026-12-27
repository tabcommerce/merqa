package paymentledger

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/testdata/nativeorder"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	p "tabcommerce.io/platform/payments"
)

func TestRefundWakeUsesObservedVersionForNextRefund(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	pin := func(version int64) {
		t.Helper()
		if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET currency_scale=2,order_version=$2 WHERE id=$1`, r.Receipt, version); err != nil {
			t.Fatal(err)
		}
	}
	receiptVersion := func() (version int64) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT order_version FROM commerce.payment_captures WHERE id=$1`, r.Receipt).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}
	pin(11)
	nativeorder.At(t, db, r.Store, 51, 11)
	r.ExternalReference = "first"
	r.Lines = map[string]Allocation{"42": {Net: 500, Quantity: 1, Taxes: map[int64]int64{7: 35, 9: 9}}}
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	nativeID := int64(79)
	prior := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" // No earlier refunds.
	var witnessed uuid.UUID
	wake := func(version, observed int64) error {
		t.Helper()
		key := uuid.NewString()
		var event uuid.UUID
		var digest string
		if err := db.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',job_id=1,due_at=now()+interval '1 minute',wake_hash=sha256(convert_to($2,'UTF8')) WHERE business_key=$1 RETURNING event_id,digest`, "refund:"+r.Command.String(), key).Scan(&event, &digest); err != nil {
			t.Fatal(err)
		}
		witness := checkoutwire.RefundWitness{Command: r.Command.String(), Version: version, ObservedVersion: observed, Refund: nativeID, Order: 51, PriorRefundsSHA256: prior}
		if witnessed != uuid.Nil {
			witness.Command = witnessed.String()
		}
		return RecheckRefund(ctx, db, r.Store, event, digest, key, &witness, nil)
	}
	witnessed = uuid.New() // Jobs attests the leased command, not any command with a matching version.
	if err := wake(12, 14); err == nil {
		t.Fatal("accepted a native receipt for another command")
	}
	witnessed = uuid.Nil
	for _, bad := range [][2]int64{{12, 0}, {12, 11}, {1, 14}} {
		if err := wake(bad[0], bad[1]); err == nil {
			t.Fatalf("accepted wrong receipt/observed version %v", bad)
		}
	}
	if receiptVersion() != 11 {
		t.Fatal("a refused witness moved the receipt")
	}
	nativeorder.At(t, db, r.Store, 51, 14) // Jobs wrote the refund at 12; other writes followed.
	if err := wake(12, 14); err != nil {
		t.Fatal(err)
	}
	if got := receiptVersion(); got != 14 {
		t.Fatalf("receipt at %d, want the observed 14", got)
	}
	r.Command, r.ExternalReference = uuid.New(), "second"
	if b, err := ClaimRefund(ctx, db, r); err != nil || b.PriorRefunded != 544 {
		t.Fatalf("next refund: %+v, %v", b, err)
	}
	var next int64
	if err := db.QueryRow(ctx, `SELECT expected_version FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&next); err != nil || next != 14 {
		t.Fatalf("next refund pinned to %d, want 14: %v", next, err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_outbox SET state='done' WHERE state='working' AND recheck_resolved`); err != nil {
		t.Fatal(err)
	}
	nativeID = 92
	if err := wake(15, 16); err == nil {
		t.Fatal("acknowledged second refund without the first native refund")
	}
	prior = "98a3ab7c340e8a033e7b37b6ef9428751581760af67bbab2b9e05d4964a8874a" // Native ID 79.
	// A later acknowledgement of the same order must not be taken back by this one.
	pin(17)
	if err := wake(15, 16); err != nil {
		t.Fatal(err)
	}
	if got := receiptVersion(); got != 17 {
		t.Fatalf("receipt moved back to %d", got)
	}
}

// A refund that failed without a provider result has no native effect to wait
// for: its wake resolves without a Woo witness and frees the receipt.
func TestFailedRefundResolvesWakeWithoutNativeWitness(t *testing.T) {
	db, r := captureFixture(t)
	seedDispatchGrant(t, db, r)
	ctx := t.Context()
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked'`); err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString()
	var event uuid.UUID
	var digest string
	if err := db.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',job_id=1,due_at=now()+interval '1 minute',wake_hash=sha256(convert_to($2,'UTF8')) WHERE business_key=$1 RETURNING event_id,digest`, "refund:"+r.Command.String(), key).Scan(&event, &digest); err != nil {
		t.Fatal(err)
	}
	denied := func(context.Context, p.Merchant) (RefundProvider, error) { return nil, p.ErrUnauthorized }
	if err := RecheckRefund(ctx, db, r.Store, event, digest, key, nil, denied); err != nil {
		t.Fatal(err)
	}
	var resolved bool
	var state string
	var version *int64
	if err := db.QueryRow(ctx, `SELECT o.recheck_resolved,r.state,r.expected_version FROM commerce.payment_outbox o JOIN commerce.payment_refunds r ON o.business_key='refund:'||r.command_id::text WHERE o.event_id=$1`, event).Scan(&resolved, &state, &version); err != nil || !resolved || state != "failed" || version != nil {
		t.Fatalf("failed refund still waits for Woo: resolved=%t state=%s version=%v: %v", resolved, state, version, err)
	}
}
