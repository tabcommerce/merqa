package paymentledger

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/storearchive"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type restoredProvider struct {
	RefundProvider
	sends   int
	command string
}

func (p *restoredProvider) Refund(_ context.Context, _ payments.Attempt, claim payments.RefundClaim, start payments.StartRefund) (string, error) {
	if err := start(); err != nil {
		return "", err
	}
	p.sends++
	p.command = claim.Command
	return "re_restored", nil
}
func (p *restoredProvider) LookupRefund(_ context.Context, _ payments.Attempt, c payments.RefundClaim, ref string) (payments.RefundObservation, error) {
	return payments.RefundObservation{Reference: ref, Amount: c.Amount, State: payments.RefundSucceeded}, nil
}

func TestRestoreDispatchesAcceptedRefundOnce(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", key.Encode())
	t.Setenv("ASSETS_DIR", t.TempDir())
	box, err := key.Public().Seal([]byte("provider-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) SELECT provider,mode,connection_generation,source,merchant,$2 FROM commerce.payment_captures WHERE id=$1`, r.Receipt, box); err != nil {
		t.Fatal(err)
	}
	if _, err = ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "store.zip")
	id := r.Store.String()
	if err = storearchive.Export(ctx, db, id, path, "restore-refund", "shop", []byte(key.Encode())); err != nil {
		t.Fatal(err)
	}
	dst := pgtest.PristinePool(t)
	if err = storearchive.Restore(ctx, dst, id, path, key, key, key, key, false); err != nil {
		t.Fatal(err)
	}
	if err = storearchive.Open(ctx, dst, id, false); err != nil {
		t.Fatal(err)
	}
	var reported []string
	if err = dst.QueryRow(ctx, "SELECT ARRAY(SELECT jsonb_array_elements_text(report->'rebuilt_payment_tasks')) FROM public.store_restore_state").Scan(&reported); err != nil || len(reported) != 1 || reported[0] != "refund:"+r.Command.String() {
		t.Fatalf("rebuilt tasks=%v err=%v", reported, err)
	}
	provider := new(restoredProvider)
	for range 2 {
		var event uuid.UUID
		var digest string
		if err = dst.QueryRow(ctx, `UPDATE commerce.payment_outbox SET state='working',job_id=1,due_at=now()+interval '1 minute',wake_hash=sha256('wake') WHERE topic='payment.recheck' AND business_key=$1 RETURNING event_id,digest`, "refund:"+r.Command.String()).Scan(&event, &digest); err != nil {
			t.Fatal(err)
		}
		err = RecheckRefund(ctx, dst, r.Store, event, digest, "wake", nil, func(context.Context, payments.Merchant) (RefundProvider, error) { return provider, nil })
		// Confirmed refunds still await the native projection witness.
		if err != nil && err != payments.ErrUnknown {
			t.Fatal(err)
		}
	}
	var state string
	if err := dst.QueryRow(ctx, "SELECT state FROM commerce.payment_refunds WHERE command_id=$1", r.Command).Scan(&state); err != nil || state != "confirmed" {
		t.Fatalf("restored refund state=%q err=%v", state, err)
	}
	if provider.sends != 1 || provider.command != r.Command.String() {
		t.Fatalf("sends=%d command=%s", provider.sends, provider.command)
	}
}
