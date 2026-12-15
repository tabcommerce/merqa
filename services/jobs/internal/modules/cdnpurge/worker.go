package cdnpurge

import (
	"context"
	"time"

	"github.com/riverqueue/river"

	"tabcommerce.io/platform/riverqueue"
)

type Args struct{}

func (Args) Kind() string { return "cdn_purge" }

type Worker struct {
	river.WorkerDefaults[Args]
	*Service
}

// Work drains committed rows. The outbox holds the due time, so restart
// recovery and repeated commit notifications may enqueue identical wakes.
func (w *Worker) Work(ctx context.Context, _ *river.Job[Args]) error {
	for i := 0; i < 32; i++ {
		ran, err := w.Deliver(ctx)
		if err != nil {
			return err
		}
		if !ran {
			break
		}
	}
	if w.Host == nil {
		return nil
	}
	open, err := w.Open(ctx)
	if !open || err != nil {
		return err
	}
	due, err := w.Queries.NextCDNPurge(ctx)
	if err != nil || !due.Valid {
		return err
	}
	return river.JobSnooze(max(time.Until(due.Time), time.Millisecond))
}

// Wake is called on startup, after store open, and on committed outbox
// notifications. Duplicate wakes cannot acquire the same live lease.
func Wake(ctx context.Context, queue *riverqueue.Client) error {
	_, err := queue.Insert(ctx, Args{}, &river.InsertOpts{Queue: "periodic"})
	return err
}
