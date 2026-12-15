// Package storejobs runs bounded store-local jobs and records their outcomes.
package storejobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	platformdb "tabcommerce.io/platform/db"
)

const alertAfter = 3
const IdleInterval = 15 * time.Minute

type visitObservation struct{ slow bool }
type Visit func(context.Context, uuid.UUID) error

// Skipped preserves a previous failure on platform contention or unavailability.
// Inapplicable ends that failure when no work is expected from the store.
type Skipped struct {
	Reason       string
	Inapplicable bool
}

func (s *Skipped) Error() string { return "skipped: " + s.Reason }

type Deps struct {
	Queries *sqlc.Queries
	Logger  *slog.Logger
	// Concurrency bounds how many stores one sweep visits at once.
	Concurrency int
	Now         func() time.Time
}

type Service struct {
	deps Deps
	// only, when set, limits sweeps to some stores (tests share one database).
	only func(uuid.UUID) bool
}

func New(deps Deps) *Service {
	if deps.Concurrency < 1 {
		deps.Concurrency = 1
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Service{deps: deps}
}

func (s *Service) SweepLocal(ctx context.Context, job string, timeout time.Duration, visit Visit) {
	ids, err := s.deps.Queries.ListVerifiedConnectionsForJob(ctx, job)
	if err != nil {
		s.deps.Logger.Error("listing stores failed", "job", job, "error", err)
		return
	}
	s.visit(ctx, job, timeout, ids, visit)
}

func (s *Service) SweepLocalStores(ctx context.Context, job string, timeout time.Duration, ids []uuid.UUID, visit Visit) {
	seen := make(map[uuid.UUID]bool, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) > 1 {
		slow, err := s.deps.Queries.ListRecentSlowVisits(ctx, sqlc.ListRecentSlowVisitsParams{Job: job, Stores: unique, Since: s.deps.Now().Add(-IdleInterval)})
		if err != nil {
			s.deps.Logger.Warn("store visit ordering unavailable", "job", job, "error", err)
		}
		clear(seen)
		for _, id := range slow {
			seen[id] = true
		}
		slices.SortStableFunc(unique, func(a, b uuid.UUID) int {
			if seen[a] == seen[b] {
				return 0
			}
			if seen[a] {
				return 1
			}
			return -1
		})
	}
	s.visit(ctx, job, timeout, unique, visit)
}

func (s *Service) visit(ctx context.Context, job string, timeout time.Duration, ids []uuid.UUID, visit Visit) {
	slots := make(chan struct{}, s.deps.Concurrency)
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, id := range ids {
		if s.only != nil && !s.only(id) {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		if ctx.Err() != nil {
			<-slots
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			child, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			start := s.deps.Now()
			err := guarded(child, visit, id)
			if ctx.Err() == nil {
				s.record(ctx, id, job, err, visitObservation{slow: s.deps.Now().Sub(start) > timeout/2})
			}
		}()
	}
}

func guarded(ctx context.Context, visit Visit, store uuid.UUID) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("visit panicked: %v", r)
		}
	}()
	return visit(ctx, store)
}

// DatabaseTimeout logs a platform timeout. Every writer of store job health
// skips recording this visit so it neither resets nor increments merchant failures.
func DatabaseTimeout(logger *slog.Logger, store uuid.UUID, job string, err error) bool {
	code := platformdb.SessionTimeoutCode(err)
	if code == "" {
		return false
	}
	logger.Warn("database timeout during store job", "sqlstate", code, "store_id", store, "job", job)
	return true
}

// record stores the outcome; the alertAfter-th consecutive failure logs one
// alert, and the first success after an alert logs the recovery.
func (s *Service) record(ctx context.Context, store uuid.UUID, job string, err error, obs visitObservation) {
	if DatabaseTimeout(s.deps.Logger, store, job, err) {
		return
	}
	var skipped *Skipped
	ok := err == nil || errors.As(err, &skipped)
	at := pgtype.Timestamptz{Time: s.deps.Now(), Valid: true}
	params := sqlc.RecordJobRunParams{Job: job, Ok: ok, VisitedAt: at, Slow: err == nil && obs.slow, Skipped: skipped != nil && !skipped.Inapplicable}
	if !ok || params.Skipped {
		params.Error = pgtype.Text{String: summary(err), Valid: true}
	}
	run, recordErr := s.deps.Queries.RecordJobRun(context.WithoutCancel(ctx), params)
	if recordErr != nil {
		s.deps.Logger.Error("recording job run failed", "store_id", store, "job", job, "error", recordErr)
		return
	}
	if params.Slow {
		s.deps.Logger.Info("slow store visit", "store_id", store, "job", job)
	}
	switch {
	case !ok && run.ConsecutiveFailures == alertAfter:
		s.deps.Logger.Error("job alert", "store_id", store, "job", job, "failures", run.ConsecutiveFailures, "error", params.Error.String)
	case ok && !params.Skipped && run.PreviousFailures >= alertAfter:
		s.deps.Logger.Info("job recovered", "store_id", store, "job", job, "failures", run.PreviousFailures)
	case !ok:
		s.deps.Logger.Warn("job failed", "store_id", store, "job", job, "failures", run.ConsecutiveFailures, "error", params.Error.String)
	}
}

// summary is what may be stored and logged: never a secret or a response body.
func summary(err error) string {
	text := err.Error()
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}
