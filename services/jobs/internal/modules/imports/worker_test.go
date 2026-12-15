package imports

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
)

// A fresh consumer must find the page enqueued and committed by a previous process.
func TestWorkerConsumesCommittedPageAfterRestart(t *testing.T) {
	db := pgtest.Pool(t)
	inserter, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	want := riverqueue.WooImportPage{Store: pgtest.Store(t, db), Session: uuid.New(), Job: uuid.New(), Revision: 41}
	if _, err = inserter.Insert(t.Context(), want, &river.InsertOpts{Queue: "woo_import"}); err != nil {
		t.Fatal(err)
	}
	seen := make(chan riverqueue.WooImportPage, 1)
	workers := river.NewWorkers()
	river.AddWorker(workers, &Worker{Apply: func(ctx context.Context, page riverqueue.WooImportPage) error {
		select {
		case seen <- page:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}})
	consumer, err := riverqueue.New(db, &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{"woo_import": {MaxWorkers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if err = consumer.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer consumer.Stop(ctx)
	select {
	case got := <-seen:
		if got != want {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
