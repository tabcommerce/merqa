package paymentoutbox

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// Deliver a later wake first, lose the earlier worker's answer, then replay
// both jobs. Only the matching live lease may acknowledge its event.
func TestReplayedAndReorderedWakesAreIdempotent(t *testing.T) {
	f, s := setup(t)
	store := uuid.New()
	earlier := f.produce(t, store, recheck, "refund:one", true)
	later := f.produce(t, store, recheck, "hold:two", true)
	f.exec(t, `UPDATE payment_outbox SET due_at=now()+ interval '1 minute' WHERE event_id=$1`, earlier.EventID)
	wakes := map[Args]string{}
	s.Recheck = func(ctx context.Context, ref Args, wake string) error {
		if _, seen := wakes[ref]; seen {
			t.Fatal("acknowledged event was delivered again")
		}
		wakes[ref] = wake
		tag, err := f.db.Exec(ctx, `UPDATE payment_outbox SET recheck_resolved=true WHERE event_id=$1 AND digest=$2 AND wake_hash=sha256(convert_to($3,'UTF8')) AND state='working' AND due_at>now() AND NOT recheck_resolved`, ref.EventID, ref.Digest, wake)
		if err == nil && tag.RowsAffected() != 1 {
			t.Fatal("wake was not bound to the leased event")
		}
		return err
	}
	for _, ref := range []Args{later, earlier} {
		if ok, err := s.Dispatch(t.Context()); !ok || err != nil {
			t.Fatalf("dispatch %v %v", ok, err)
		}
		if err := s.Work(t.Context(), f.job(t, ref)); err != nil {
			t.Fatal(err)
		}
		f.exec(t, `UPDATE payment_outbox SET due_at=now() WHERE event_id=$1 AND state='ready'`, earlier.EventID)
	}
	for _, ref := range []Args{earlier, later} {
		if err := s.Work(t.Context(), f.job(t, ref)); err != nil {
			t.Fatal(err)
		}
	}
	if len(wakes) != 2 || wakes[earlier] == wakes[later] {
		t.Fatal("independent events shared a wake")
	}
	f.count(t, 2, `SELECT count(*) FROM payment_outbox WHERE state='done' AND wake_hash IS NULL`)
	f.count(t, 2, `SELECT count(*) FROM payment_outbox_receipts`)
}
