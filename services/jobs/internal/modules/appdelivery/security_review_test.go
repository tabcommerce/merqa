package appdelivery

import (
	"testing"
	"time"
)

// A worker dies after it claimed the uninstall notice. The sealed destination must
// not outlive the round: the next sweep sends again, or closes the round.
func TestReviewNoticeSurvivesDeadWorkerAndStillCleansUp(t *testing.T) {
	for _, tc := range []struct {
		attempts, hits int
		state          string
	}{{1, 1, "accepted"}, {MaxAttempts, 0, "failed"}} {
		w, id, event := noticeFixture(t, true, 204)
		if _, err := w.db.Exec(t.Context(), `UPDATE app_event_deliveries SET state='sending',attempts=$1,total_attempts=$1,lease_until=$2 WHERE event_id=$3`, tc.attempts, w.clock.Add(Lease), event); err != nil {
			t.Fatal(err)
		}
		s := w.service(nil, true)
		w.deliver(s)
		if len(w.received()) != 0 {
			t.Fatal("sent under another worker's lease")
		}
		w.clock = w.clock.Add(Lease + time.Second)
		w.deliver(s)
		if len(w.received()) != tc.hits {
			t.Fatal("requests", len(w.received()))
		}
		assertNoticeDone(t, w, id, event, tc.state)
	}
}
