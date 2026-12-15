package riverqueue

import (
	"context"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"tabcommerce.io/platform/pgtest"
)

type probeArgs struct{}

func (probeArgs) Kind() string { return "wake_probe" }

type probeWorker struct {
	river.WorkerDefaults[probeArgs]
	done chan struct{}
}

func (p *probeWorker) Work(context.Context, *river.Job[probeArgs]) error {
	p.done <- struct{}{}
	return nil
}
func TestRiverRunsOnlyWithWork(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	workers := river.NewWorkers()
	done := make(chan struct{}, 1)
	river.AddWorker(workers, &probeWorker{done: done})
	client, err := New(db, &river.Config{Workers: workers, PollOnly: true, Queues: map[string]river.QueueConfig{"default": {MaxWorkers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	o := NewOnDemand(db, client)
	o.idle = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if due, err := o.Turn(ctx); err != nil || !due.IsZero() || o.running {
		t.Fatalf("empty queue: %v %v", due, err)
	}
	if _, err := client.Insert(ctx, probeArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Stop(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("job missed")
	}
	for o.running && ctx.Err() == nil {
		if _, err := o.Turn(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if o.running {
		t.Fatal("client still running")
	}
	// Simulate a process crash after a claim. This is the only outstanding row:
	// its running state must start River and allow its rescuer to retry it.
	stuck, err := client.Insert(ctx, probeArgs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE river_job SET state='running',attempt=1,attempted_by=ARRAY['old'],attempted_at=now()-interval '3 hours' WHERE id=$1`, stuck.Job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("River did not rescue a crashed job after restart")
	}
}
