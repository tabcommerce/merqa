package schedule

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/membudget"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/wake"
)

// RuntimeClient leaves periodic insertion to durable deadlines. Producers may
// insert into this client before Start and while the workers are stopped.
func (s *Service) RuntimeClient(jobs []Job, workers *river.Workers, extraQueues ...string) (*riverqueue.Client, error) {
	cfg, err := riverConfig(jobs, workers, s.logger, extraQueues...)
	if err != nil {
		return nil, err
	}
	cfg.PeriodicJobs = nil
	// River listens for immediate follow-up work while running. The client
	// releases its listener when the on-demand runtime stops.
	cfg.PollOnly = false
	return riverqueue.New(s.db, cfg)
}

func (s *Service) RegisterRuntime(timer *wake.Scheduler, jobs []Job, queue *riverqueue.Client) error {
	clients := riverqueue.NewOnDemand(s.db, queue)
	// Maintenance may perform long external I/O (for example archive uploads).
	// Keep it off the deadline dispatcher so it cannot starve payment or delivery.
	tracked := map[string]bool{"support_duty": true, "support_wake": true, "support_cleanup": true, "purchase_renewal": true, "purchase_mail": true, "purchase_events": true, "theme_publication": true, "theme_snapshots": true, "merchant_media_publish": true, "review_media_validate": true, "meta_funnel": true, "payment_outbox": true, "application_events": true}
	// Long-running tasks get a serial scheduler turn of their own. They
	// neither occupy the shared periodic queue nor block housekeeping.
	q := sqlc.New(s.db)
	direct := map[string]deadlineQuery{
		"store_exit_archives":   q.NextExitArchiveDeadline,
		"privacy_erasures":      q.NextPrivacyErasureDeadline,
		"product_feeds":         q.NextFeedDeadline,
		"oneclick_unsubscribes": q.NextUnsubscribeDeadline,
	}
	for _, job := range jobs {
		if read := direct[job.Name]; read != nil {
			if err := timer.RegisterWork(job.Name, job.deadlineTurn(read)); err != nil {
				return err
			}
			tracked[job.Name] = true
		}
	}
	lastMaintenance := make(map[string]time.Time)
	if err := timer.Register("store_maintenance", func(ctx context.Context) (time.Time, error) {
		var failures error
		for _, j := range jobs {
			if tracked[j.Name] || time.Since(lastMaintenance[j.Name]) < j.Every {
				continue
			}
			if ctx.Err() != nil {
				return time.Time{}, ctx.Err()
			}
			run, cancel := context.WithTimeout(ctx, j.Timeout)
			err := j.runBudgeted(run)
			cancel()
			if err != nil {
				failures = errors.Join(failures, err)
				continue
			}
			lastMaintenance[j.Name] = time.Now()
		}
		return time.Time{}, failures
	}); err != nil {
		return err
	}
	type sweep struct{ due, retry time.Time }
	last := make(map[string]sweep)
	return timer.RegisterWork("store_jobs", func(ctx context.Context) (time.Time, error) {
		rows, err := q.RuntimeDeadlines(ctx)
		if err != nil {
			return time.Time{}, err
		}
		due := make(map[string]time.Time, len(rows))
		for _, row := range rows {
			due[row.Name] = row.DueAt.Time
		}
		var next time.Time
		earliest := func(at time.Time) {
			if !at.IsZero() && (next.IsZero() || at.Before(next)) {
				next = at
			}
		}
		var batch []river.InsertManyParams
		var turns []sweep
		for _, j := range jobs {
			at, exists := due[j.Name]
			if !exists {
				delete(last, j.Name)
				continue
			}
			runAt := at
			if prev := last[j.Name]; prev.due.Equal(at) && prev.retry.After(runAt) {
				runAt = prev.retry
			}
			if time.Now().Before(runAt) {
				earliest(runAt)
				continue
			}
			batch = append(batch, river.InsertManyParams{Args: Args{Name: j.Name}, InsertOpts: riverqueue.PeriodicOptions()})
			retry := time.Now().Add(j.Every)
			turns = append(turns, sweep{at, retry})
			earliest(retry)
		}
		if len(batch) > 0 {
			inserted, err := queue.InsertMany(ctx, batch)
			if err != nil {
				return time.Time{}, err
			}
			for i, result := range inserted {
				// If the previous sweep still owns the unique job, retry on
				// its completion signal. Only throttle an unchanged deadline
				// for which we actually started a sweep.
				if !result.UniqueSkippedAsDuplicate {
					name := batch[i].Args.(Args).Name
					last[name] = turns[i]
				}
			}
		}
		until, err := clients.Turn(ctx)
		earliest(until)
		eventbus.NotifyCommitted()
		return next, err
	})
}

type deadlineQuery func(context.Context) (pgtype.Timestamptz, error)

// Each turn rereads after the sweep, including any durable retries it wrote.
// A claim conflict can leave the same overdue head. Keep a local cooldown
// across hints in that case. Feed and unsubscribe also have sender rate limits.
func (j Job) deadlineTurn(read deadlineQuery) func(context.Context) (time.Time, error) {
	var previous, retry time.Time
	// The storefront needs a published key before it can create the first
	// unsubscribe. Retry publication even if no request exists to wake us.
	var publishAt time.Time
	if j.Name == "oneclick_unsubscribes" {
		publishAt = time.Now()
	}
	throttled := !publishAt.IsZero() || j.Name == "product_feeds"
	next := func(ctx context.Context) (time.Time, error) {
		at, err := wake.DueTime(read(ctx))
		if err != nil {
			return time.Time{}, err
		}
		if !at.IsZero() && (throttled || at.Equal(previous)) && retry.After(at) && retry.After(time.Now()) {
			at = retry
		}
		if !publishAt.IsZero() && (at.IsZero() || publishAt.Before(at)) {
			at = publishAt
		}
		return at, nil
	}
	return func(ctx context.Context) (time.Time, error) {
		at, err := next(ctx)
		if err != nil || at.IsZero() || at.After(time.Now()) {
			return at, err
		}
		run, cancel := context.WithTimeout(ctx, j.Timeout)
		err = j.runBudgeted(run)
		cancel()
		if err != nil {
			return time.Time{}, err
		}
		previous, retry = at, time.Now().Add(j.Every)
		if !publishAt.IsZero() {
			publishAt = time.Now().Add(wake.SafetyInterval)
		}
		return next(ctx)
	}
}

// Reserve before a sweep can claim work, open rows or start a transaction.
// Payment, event delivery and ordinary housekeeping have no bulk allocation.
func (j Job) runBudgeted(ctx context.Context) error {
	var size int64
	switch j.Name {
	case "store_exit_archives", "product_feeds", "theme_snapshots", "theme_publication":
		size = 48 << 20
	case "merchant_media_publish", "review_media_validate":
		size = 96 << 20
	}
	if size > 0 {
		b := membudget.Store()
		release, err := b.Acquire(ctx, size, membudget.Background, 5*time.Second)
		if err != nil {
			return err
		}
		defer release()
		if size > 64<<20 && b != nil && b.DropIdle != nil {
			b.DropIdle()
		}
	}
	j.Run(ctx)
	return nil
}
