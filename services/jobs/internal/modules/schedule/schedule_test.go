package schedule

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
)

func TestRiverPeriodicJobs(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := riverqueue.Migrate(context.Background(), db, logger); err != nil {
		t.Fatal(err)
	}
	ran := make(chan struct{}, 10)
	var active, overlap atomic.Int32
	job := Job{Name: "fixture_periodic", Every: time.Second, Timeout: time.Minute, Run: func(ctx context.Context) {
		if active.Add(1) > 1 {
			overlap.Add(1)
		}
		defer active.Add(-1)
		select {
		case ran <- struct{}{}:
		case <-ctx.Done():
		}
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result := make(chan error, 2)
	for range 2 {
		s := New(db, logger)
		go func() { result <- s.Run(ctx, job) }()
	}
	for range 2 {
		select {
		case <-ran:
		case <-ctx.Done():
			t.Fatal("periodic job did not run")
		}
	}
	cancel()
	for range 2 {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	if overlap.Load() != 0 {
		t.Fatal("periodic executions overlapped")
	}
}

// JOB-13/JOB-14: bounded periodic workers, and a crashed run blocks its task only briefly.
func TestRiverConfigBoundsWorkersAndRescuesStuckJobs(t *testing.T) {
	jobs := make([]Job, 0, 22)
	for i := range 22 {
		jobs = append(jobs, Job{Name: fmt.Sprintf("task_%d", i), Every: time.Minute, Timeout: time.Duration(i+1) * 10 * time.Second, Run: func(context.Context) {}})
	}
	jobs[7].Timeout = time.Hour
	cfg, err := riverConfig(jobs, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Queues["periodic"].MaxWorkers; got != 2 {
		t.Fatalf("periodic queue has %d workers for %d tasks", got, len(jobs))
	}
	if cfg.RescueStuckJobsAfter != rescueAfter || rescueAfter != 2*time.Minute {
		t.Fatalf("stuck jobs are rescued after %s (rescueAfter=%s), want 2m0s", cfg.RescueStuckJobsAfter, rescueAfter)
	}
	byName := make(map[string]Job, len(jobs))
	for _, j := range jobs {
		byName[j.Name] = j
	}
	w := &worker{jobs: byName, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if got := w.Timeout(&river.Job[Args]{Args: Args{Name: jobs[7].Name}}); got != jobs[7].Timeout+rescueGrace {
		t.Fatalf("worker timeout = %s, want %s", got, jobs[7].Timeout+rescueGrace)
	}
	small, err := riverConfig(jobs[:2], nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if small.Queues["periodic"].MaxWorkers != 2 || small.RescueStuckJobsAfter != rescueAfter {
		t.Fatalf("small configuration: %+v rescue %s", small.Queues["periodic"], small.RescueStuckJobsAfter)
	}
}

func TestTaskEndsAtItsOwnTimeout(t *testing.T) {
	w := &worker{
		jobs:   map[string]Job{"bounded": {Name: "bounded", Every: time.Minute, Timeout: 5 * time.Millisecond, Run: func(ctx context.Context) { <-ctx.Done() }}},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	done := make(chan error, 1)
	go func() {
		done <- w.Work(context.Background(), &river.Job[Args]{Args: Args{Name: "bounded"}})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Work returned %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Work did not end at task.Timeout")
	}
}

func TestCrashedShortTaskIsRescuedWhileALongTaskIsLeftRunning(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := riverqueue.Migrate(context.Background(), db, logger); err != nil {
		t.Fatal(err)
	}
	inserter, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	shortName := fmt.Sprintf("rescue_short_%d", time.Now().UnixNano())
	longName := fmt.Sprintf("rescue_long_%d", time.Now().UnixNano())
	jobIDs := make([]int64, 0, 2)
	for _, name := range []string{shortName, longName} {
		inserted, err := inserter.Insert(ctx, Args{Name: name}, riverqueue.PeriodicOptions())
		if err != nil {
			t.Fatal(err)
		}
		jobIDs = append(jobIDs, inserted.Job.ID)
	}
	if _, err := db.Exec(ctx, `UPDATE river_job SET state = 'running', attempt = 1, attempted_at = now() - interval '3 minutes', attempted_by = ARRAY['dead'] WHERE id = ANY($1)`, jobIDs); err != nil {
		t.Fatal(err)
	}
	shortRan := make(chan struct{}, 4)
	var longRan atomic.Int32
	jobs := []Job{
		{Name: shortName, Every: time.Minute, Timeout: time.Minute, Run: func(context.Context) { shortRan <- struct{}{} }},
		{Name: longName, Every: time.Minute, Timeout: time.Hour, Run: func(context.Context) { longRan.Add(1) }},
	}
	queue, err := New(db, logger).Client(jobs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = queue.Stop(stopCtx)
		_, _ = db.Exec(context.Background(), `DELETE FROM river_job WHERE id = ANY($1) OR (kind = 'periodic_sweep' AND args->>'name' IN ($2, $3))`, jobIDs, shortName, longName)
	}()
	select {
	case <-shortRan:
	case <-ctx.Done():
		t.Fatal("crashed short task was not rescued while a long task was registered")
	}
	if longRan.Load() != 0 {
		t.Fatalf("long task ran %d times, want 0", longRan.Load())
	}
	var state string
	var attempt int
	var attemptedBy []string
	if err := db.QueryRow(ctx, `SELECT state::text, attempt, attempted_by FROM river_job WHERE id = $1`, jobIDs[1]).Scan(&state, &attempt, &attemptedBy); err != nil {
		t.Fatal(err)
	}
	if state != "running" || attempt != 1 || !slices.Equal(attemptedBy, []string{"dead"}) {
		t.Fatalf("long task = (state=%q, attempt=%d, attempted_by=%v), want (running, 1, [dead])", state, attempt, attemptedBy)
	}
}

// JOB-14: a sweep that used its whole timeout is done; River must not run it again at once.
func TestTimedOutSweepIsNotRetried(t *testing.T) {
	w := &worker{jobs: map[string]Job{"slow": {Name: "slow", Every: time.Minute, Timeout: time.Millisecond, Run: func(ctx context.Context) { <-ctx.Done() }}},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if err := w.Work(ctx, &river.Job[Args]{Args: Args{Name: "slow"}}); err != nil {
		t.Fatalf("timed-out sweep returned %v; River would retry it at once", err)
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if err := w.Work(stopped, &river.Job[Args]{Args: Args{Name: "slow"}}); err == nil {
		t.Fatal("a sweep interrupted by shutdown reported success")
	}
}

type blockedPurchaseArgs struct{}

func (blockedPurchaseArgs) Kind() string { return "purchase_queue_probe" }

type blockedPurchase struct {
	river.WorkerDefaults[blockedPurchaseArgs]
	entered chan struct{}
	release chan struct{}
}

func (b *blockedPurchase) Work(ctx context.Context, _ *river.Job[blockedPurchaseArgs]) error {
	b.entered <- struct{}{}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.release:
		return nil
	}
}
func TestPeriodicJobsRunWhilePurchaseWorkersAreBusy(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	w := &blockedPurchase{entered: make(chan struct{}, 4), release: make(chan struct{})}
	workers := river.NewWorkers()
	river.AddWorker(workers, w)
	executed := make(chan struct{}, 2)
	queue, err := New(db, logger).Client([]Job{{Name: "independent", Every: time.Minute, Timeout: time.Minute, Run: func(context.Context) { executed <- struct{}{} }}}, workers)
	if err != nil {
		t.Fatal(err)
	}
	if err = queue.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer queue.Stop(ctx)
	defer close(w.release)
	select {
	case <-executed:
	case <-ctx.Done():
		t.Fatal("startup sweep unavailable")
	}
	for range 2 {
		if _, err = queue.Insert(ctx, blockedPurchaseArgs{}, &river.InsertOpts{Queue: "meta_purchases"}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		select {
		case <-w.entered:
		case <-ctx.Done():
			t.Fatal("purchase workers unavailable")
		}
	}
	if _, err = queue.Insert(ctx, Args{Name: "independent"}, &river.InsertOpts{Queue: "periodic"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-executed:
	case <-ctx.Done():
		t.Fatal("purchases starved operational sweeps")
	}
}
