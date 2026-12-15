// Package schedule registers existing periodic business sweeps with River.
package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/riverqueue"
)

// NotificationWorkers is how many notification email jobs one process works at once.
const NotificationWorkers = 2

// PurchaseQueue isolates third-party HTTP work from operational sweeps and email.
const PurchaseQueue = "meta_purchases"

// rescueAfter is how long a running row may sit before River's rescuer considers it. River then
// ignores a row whose own worker timeout has not elapsed (v0.51.1 job_rescuer.go, makeRetryDecision),
// so a task is rescued at the later of this and Timeout below: a short task no longer waits for the
// longest task's timeout (River's default is an hour, during which the unique running row blocks the
// task and its RunOnStart).
const rescueAfter = 2 * time.Minute

// rescueGrace separates a task's own deadline from the timeout River sees, so a task that is still
// returning at its deadline is not taken for one a dead process left behind.
const rescueGrace = time.Minute

type Job struct {
	Name    string
	Every   time.Duration
	Timeout time.Duration
	Run     func(context.Context)
	Watch   func(context.Context) error // optional commit/deadline hints for the same durable sweep
	Close   func()
}
type Service struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

func New(db *pgxpool.Pool, logger *slog.Logger) *Service { return &Service{db, logger} }

type Args = riverqueue.PeriodicArgs

type worker struct {
	river.WorkerDefaults[Args]
	jobs   map[string]Job
	logger *slog.Logger
}

func (w *worker) Work(ctx context.Context, j *river.Job[Args]) error {
	task, ok := w.jobs[j.Args.Name]
	if !ok {
		return river.JobCancel(fmt.Errorf("periodic task %q is not registered in this edition", j.Args.Name))
	}
	taskCtx, cancel := context.WithTimeout(ctx, task.Timeout)
	defer cancel()
	if err := task.runBudgeted(taskCtx); err != nil {
		return err
	}
	// A sweep that used its whole timeout is over: the next period runs it again. Returning the
	// deadline error would make River retry it at once, with the same slow stores. Shutdown
	// (a cancelled context) still reports an error so the run is retried after restart.
	if errors.Is(taskCtx.Err(), context.DeadlineExceeded) {
		w.logger.Warn("periodic task reached its timeout", "task", task.Name, "timeout", task.Timeout)
		return nil
	}
	return ctx.Err()
}
func (w *worker) Timeout(j *river.Job[Args]) time.Duration {
	if task, ok := w.jobs[j.Args.Name]; ok {
		return task.Timeout + rescueGrace
	}
	return time.Minute
}

func (s *Service) Client(jobs []Job, workers *river.Workers, extraQueues ...string) (*riverqueue.Client, error) {
	config, err := riverConfig(jobs, workers, s.logger, extraQueues...)
	if err != nil {
		return nil, err
	}
	return riverqueue.New(s.db, config)
}

// riverConfig registers the tasks. Queue concurrency is bounded for the Jobs pool. Each task runs under its own Timeout and reports Timeout plus
// rescueGrace to River, so River rescues crashed rows after max(rescueAfter, Timeout+rescueGrace)
// instead of blocking short tasks behind the longest registered sweep.
func riverConfig(jobs []Job, workers *river.Workers, logger *slog.Logger, extraQueues ...string) (*river.Config, error) {
	if workers == nil {
		workers = river.NewWorkers()
	}
	w := &worker{jobs: map[string]Job{}, logger: logger}
	periodic := make([]*river.PeriodicJob, 0, len(jobs))
	for _, j := range jobs {
		if j.Name == "" || j.Every <= 0 || j.Timeout <= 0 || j.Run == nil {
			return nil, fmt.Errorf("invalid periodic task %q", j.Name)
		}
		if _, exists := w.jobs[j.Name]; exists {
			return nil, fmt.Errorf("duplicate periodic task %q", j.Name)
		}
		w.jobs[j.Name] = j
		periodic = append(periodic, river.NewPeriodicJob(river.PeriodicInterval(j.Every), func() (river.JobArgs, *river.InsertOpts) {
			return Args{Name: j.Name}, riverqueue.PeriodicOptions()
		}, &river.PeriodicJobOpts{ID: j.Name, RunOnStart: j.Every < time.Hour}))
	}
	river.AddWorker(workers, w)
	config := &river.Config{Logger: logger, Workers: workers,
		// event_replay: operators' replays of quarantined events (eventquarantine.Replayer), a few at a time.
		Queues:                      map[string]river.QueueConfig{PurchaseQueue: {MaxWorkers: 2}, "periodic": {MaxWorkers: 2}, "notifications": {MaxWorkers: NotificationWorkers}, "payment_outbox": {MaxWorkers: 2}, platformevents.ReplayQueue: {MaxWorkers: 1}},
		PeriodicJobs:                periodic,
		RescueStuckJobsAfter:        rescueAfter,
		CompletedJobRetentionPeriod: 24 * time.Hour, CancelledJobRetentionPeriod: 7 * 24 * time.Hour, DiscardedJobRetentionPeriod: 7 * 24 * time.Hour}
	for _, name := range extraQueues {
		config.Queues[name] = river.QueueConfig{MaxWorkers: 1}
	}
	return config, nil
}
func (s *Service) Run(ctx context.Context, jobs ...Job) error {
	defer func() {
		for _, j := range jobs {
			if j.Close != nil {
				j.Close()
			}
		}
	}()
	client, err := s.Client(jobs, nil)
	if err != nil {
		return err
	}
	if err = client.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	stop, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return client.Stop(stop)
}
