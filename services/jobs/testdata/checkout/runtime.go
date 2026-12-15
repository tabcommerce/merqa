package checkout

import (
	"context"
	"log/slog"

	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"tabcommerce.io/jobs/internal/modules/paymentoutbox"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/platform/wake"
)

// IdleRefundRuntime runs the production deadline scheduler, River client and
// payment worker against the same committed database as the admin route.
func IdleRefundRuntime(t *testing.T, db *pgxpool.Pool, address string, timer *wake.Scheduler) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	logger := slog.New(slog.DiscardHandler)
	recheck, err := paymentoutbox.RecheckClient(address, db)
	if err != nil {
		t.Fatal(err)
	}
	facts := &paymentoutbox.Service{DB: db, Logger: logger, Recheck: recheck}
	workers := river.NewWorkers()
	river.AddWorker(workers, facts)
	warm := make(chan struct{})
	jobs := []schedule.Job{
		{Name: "theme_publication", Every: time.Minute, Timeout: time.Second, Run: func(context.Context) { close(warm) }},
		{Name: "payment_outbox", Every: 5 * time.Second, Timeout: 20 * time.Second, Run: facts.Sweep},
	}
	s := schedule.New(db, logger)
	client, err := s.RuntimeClient(jobs, workers)
	if err != nil {
		t.Fatal(err)
	}
	facts.Queue = client

	if err = s.RegisterRuntime(timer, jobs, client); err != nil {
		t.Fatal(err)
	}
	// Start with a completed shop operation, then wait for the real
	// one-minute inactivity policy to stop the client.
	if _, err = client.Insert(ctx, schedule.Args{Name: "theme_publication"}, &river.InsertOpts{Queue: "periodic"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = timer.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done; _ = client.Stop(context.Background()) })
	select {
	case <-warm:
	case <-time.After(5 * time.Second):
		t.Fatal("warm-up River job did not run")
	}
	select {
	case <-client.Stopped():
	case <-time.After(75 * time.Second):
		t.Fatal("River did not stop after warm-up")
	}
}
