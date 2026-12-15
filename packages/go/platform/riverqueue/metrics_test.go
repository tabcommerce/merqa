package riverqueue

import (
	"context"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/pgtest"
)

func TestQueueSnapshot(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	s := new(enginemetrics.Snapshot)
	ctx := enginemetrics.WithSnapshot(t.Context(), s)
	scheduled := time.Now().Truncate(time.Second).Add(-2 * time.Minute)
	_, err := db.Exec(ctx, `INSERT INTO river_job(kind,args,max_attempts,state,scheduled_at) VALUES
 ('probe','{}',2,'scheduled',now()+interval '1 hour'),
 ('probe','{}',2,'retryable',$1)`, scheduled)
	if err != nil {
		t.Fatal(err)
	}
	o := NewOnDemand(db, nil)
	o.running = true
	if _, err = o.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Text(scheduled.Add(2 * time.Minute)); !strings.Contains(got, "merqa_queue_oldest_age_seconds 120\n") {
		t.Fatal(got)
	}
	before := s.Text(scheduled)
	failed, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = o.Turn(failed); err == nil || s.Text(scheduled) != before {
		t.Fatal("failed inspection replaced prior sample")
	}
	if _, err = db.Exec(ctx, "DELETE FROM river_job WHERE state='retryable'"); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Text(time.Now()); strings.Contains(got, "oldest") {
		t.Fatal(got)
	}
}
