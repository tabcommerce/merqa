// Package unsubscribe drains the one-click unsubscribes the central Storefront recorded for review emails
// (notifications.md "One-click unsubscribe"): for each request it makes the Bridge call the storefront review
// page makes, until the Bridge gives a definitive answer, and it publishes the sealing public keys the
// Storefront seals requests for.
package unsubscribe

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/jobs/internal/modules/storejobs"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
)

const (
	// Job names the sweep in store_job_status, where the Ops store list counts failing jobs.
	Job = "oneclick_unsubscribes"
	// Every is the sweep period and PerStore how many requests of one store a sweep sends: at most 30 Bridge
	// calls a minute per store, retries included.
	Every    = 10 * time.Second
	PerStore = 5

	callTimeout = 10 * time.Second
	// budget: no store visit and no call starts later than this into a sweep; a call started before it runs its
	// own callTimeout, so every call and the outcome writes end well before the sweep's one-minute River timeout.
	budget       = 40 * time.Second
	writeTimeout = 5 * time.Second
	// Window and MinAttempts: a request becomes failed only after at least MinAttempts answers from the store's
	// Bridge spread over Window from the first one. A failed request keeps its credential and is tried hourly
	// until Retention.
	Window      = 72 * time.Hour
	MinAttempts = 20
	FailedEvery = time.Hour
	// Retention keeps every request (finished ones without their credential) so Jobs skips queued review mail of
	// the purchase for longer than a review link lives (120 days); then the row is deleted.
	Retention = 130 * 24 * time.Hour
)

// Backoff is the wait after the nth attempt of a pending request: 30 s doubling, at most an hour.
func Backoff(attempts int32) time.Duration {
	wait := 30 * time.Second
	for i := int32(1); i < attempts && wait < time.Hour; i++ {
		wait *= 2
	}
	return min(wait, time.Hour)
}

type Service struct {
	DB      *pgxpool.Pool
	Key     *sealedbox.PrivateKey
	resolve func(context.Context, uuid.UUID, notifications.UnsubscribeRequest) (Outcome, int, bool, bool)
	Logger  *slog.Logger
	Now     func() time.Time
	// CallTimeout and Budget override the default time limits (tests).
	CallTimeout, Budget time.Duration
}

// Outcome of one Bridge answer.
type Outcome string

const (
	Done    Outcome = "done"    // unsubscribed (or already)
	Refused Outcome = "refused" // the Bridge does not know the purchase: definitive
	Retry   Outcome = "retry"   // anything else
)

// Publish writes Jobs' sealing public keys, current first.
func (s *Service) Publish(ctx context.Context) error {
	var keys []byte
	for _, public := range s.Key.Publics() {
		keys = append(keys, public[:]...)
	}
	return sqlc.New(s.DB).PublishSealingKeys(ctx, keys)
}

// Run is one sweep: publish Jobs' keys, claim the due requests, visit each store in the claim's order, prune.
func (s *Service) Run(ctx context.Context) {
	if err := s.Publish(ctx); err != nil {
		s.Logger.Error("publishing the sealing public keys failed", "error", err)
	}
	deadline := s.Now().Add(cmp.Or(s.Budget, budget))
	q := sqlc.New(s.DB)
	rows, err := q.ClaimOneClickUnsubscribes(ctx, PerStore)
	if err != nil {
		s.Logger.Error("claiming one-click unsubscribes failed", "error", err)
		return
	}
	if len(rows) > 0 {
		slices.SortFunc(rows, func(a, b sqlc.ClaimOneClickUnsubscribesRow) int { return cmp.Compare(a.Rank, b.Rank) })
		s.store(ctx, deadline, rows[0].StoreID, rows)
	}
	write, done := s.writeContext(ctx)
	defer done()
	if _, err := q.PruneOneClickUnsubscribes(write, pgtype.Timestamptz{Time: s.Now().Add(-Retention), Valid: true}); err != nil {
		s.Logger.Error("pruning one-click unsubscribes failed", "error", err)
	}
	// A store with nothing left to send stops counting as failing this job.
	if err := q.ClearOneClickVisits(write); err != nil {
		s.Logger.Error("clearing finished one-click unsubscribe visits failed", "error", err)
	}
}

// writeContext outlives the sweep's deadline: an answer the Bridge gave is always recorded.
func (s *Service) writeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
}

type outcomes struct {
	sqlc.RecordOneClickOutcomesParams
}

func (o *outcomes) add(r sqlc.ClaimOneClickUnsubscribesRow, state string, next time.Time, tried, reached bool, status int) {
	o.Ids = append(o.Ids, r.ID)
	o.States = append(o.States, state)
	o.NextAttempts = append(o.NextAttempts, pgtype.Timestamptz{Time: next, Valid: true})
	o.Tried = append(o.Tried, tried)
	o.Reached = append(o.Reached, reached)
	o.Statuses = append(o.Statuses, int32(storedStatus(status)))
}

// storedStatus is the status the row keeps: an HTTP status as answered, anything outside 0–599 (a Bridge or
// proxy answering 999, say) as 599, the highest the column takes, so no answer can void its visit's write.
func storedStatus(status int) int {
	if status < 0 || status > 599 {
		return 599
	}
	return status
}

// slice is the outcomes from..to.
func (o *outcomes) slice(from, to int) sqlc.RecordOneClickOutcomesParams {
	return sqlc.RecordOneClickOutcomesParams{Ids: o.Ids[from:to], States: o.States[from:to], NextAttempts: o.NextAttempts[from:to], Tried: o.Tried[from:to], Reached: o.Reached[from:to], Statuses: o.Statuses[from:to]}
}

// record writes a visit's outcomes in one statement. When the statement fails on a row's data (an integrity
// violation, SQLSTATE class 23, or an exception a trigger raised, class P0) each half is written the same way, so a
// row that cannot be written (at most five a visit, so at most nine statements) never voids its neighbours'
// outcomes. Any other failure is the database itself (a lost connection, a timeout): splitting would only repeat
// it, so it is logged once and the rows stay leased. It reports whether every row was written; a row left
// unwritten is tried again after the lease.
func (s *Service) record(ctx context.Context, store uuid.UUID, q *sqlc.Queries, o *outcomes) (bool, error) {
	ok, broken := s.recordRange(ctx, store, q, o, 0, len(o.Ids))
	if broken != nil {
		s.Logger.Error("recording one-click unsubscribe answers failed", "store_id", store, "error", broken)
	}
	return ok, broken
}

// recordRange writes outcomes from..to, splitting on a data error; broken is a non-data error, which stops it.
func (s *Service) recordRange(ctx context.Context, store uuid.UUID, q *sqlc.Queries, o *outcomes, from, to int) (ok bool, broken error) {
	if from >= to {
		return true, nil
	}
	err := q.RecordOneClickOutcomes(ctx, o.slice(from, to))
	switch {
	case err == nil:
		return true, nil
	case !dataError(err):
		return false, err
	case to-from == 1:
		s.Logger.Error("recording a one-click unsubscribe answer failed", "store_id", store, "error", err)
		return false, nil
	}
	middle := (from + to) / 2
	left, broken := s.recordRange(ctx, store, q, o, from, middle)
	if broken != nil {
		return false, broken
	}
	right, broken := s.recordRange(ctx, store, q, o, middle, to)
	return left && right, broken
}

// dataError: the statement failed on a row's data, not on the database: SQLSTATE class 23 or P0.
func dataError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "23") || strings.HasPrefix(pgErr.Code, "P0"))
}

// release gives rows back untried: state kept, due at once, nothing counted.
func (o *outcomes) release(r sqlc.ClaimOneClickUnsubscribesRow, now time.Time) {
	o.add(r, r.State, now, false, false, 0)
}

// store visits one store: its requests one after another, each starting only before the deadline and stopping at
// the first timeout or network error (the rest are released). The visit's outcomes are written in one statement on
// a context detached from the deadline. A store not reached in time, or whose connection could not be read, has
// its requests released and no visit recorded: it is not the store's failure. A process that dies before the write
// leaves the requests leased; they are tried again after the lease (the Bridge calls are idempotent).
func (s *Service) store(ctx context.Context, deadline time.Time, store uuid.UUID, rows []sqlc.ClaimOneClickUnsubscribesRow) {
	q := sqlc.New(s.DB)
	out := outcomes{sqlc.RecordOneClickOutcomesParams{}}
	write := func(visit string, record bool) {

		w, done := s.writeContext(ctx)
		defer done()
		ok, err := s.record(w, store, q, &out)
		if storejobs.DatabaseTimeout(s.Logger, store, Job, err) {
			return
		}
		if !ok && record {
			// The visit failed for the platform, not the store: Ops sees it (no backoff), and the unwritten rows come
			// back. A store never visited (its rows released) is not marked.
			visit = "outcome_write"
		}
		if !record {
			return
		}
		params := sqlc.RecordJobRunParams{Job: Job, Ok: visit == ""}
		if visit != "" {
			params.Error = pgtype.Text{String: visit, Valid: true}
		}
		if _, err := q.RecordJobRun(w, params); err != nil {
			s.Logger.Error("recording the one-click unsubscribe visit failed", "store_id", store, "error", err)
		}
	}
	releaseAll := func() {
		for _, r := range rows {
			out.release(r, s.Now())
		}
		write("", false)
	}
	if !s.Now().Before(deadline) || ctx.Err() != nil {
		releaseAll()
		return
	}
	visit := ""
	stopped, definitive := false, false
	for _, r := range rows {
		switch {
		case stopped || !s.Now().Before(deadline) || ctx.Err() != nil:
			out.release(r, s.Now())
			continue
		}
		outcome, status, reached, transport := s.call(ctx, store, r)
		if outcome != Retry {
			out.add(r, string(outcome), s.Now(), true, true, status)
			definitive = true
			continue
		}
		if transport && ctx.Err() != nil {
			out.release(r, s.Now()) // the sweep is being stopped, not the store failing
			continue
		}
		state, next := s.retry(r, reached, status)
		out.add(r, state, next, true, reached, status)
		if visit == "" {
			visit = failure(status, reached, transport)
		}
		stopped = transport
	}
	// The claim backs off a store whose visit ended unreachable or whose Bridge answered nothing definitive
	// (bridge_<status>); a store that answered some requests is only partly failing and is not held back.
	switch {
	case stopped:
		visit = "unreachable"
	case definitive && strings.HasPrefix(visit, "bridge_"):
		visit += "_partial"
	}
	write(visit, true)
}

func failure(status int, reached, transport bool) string {
	switch {
	case transport:
		return "unreachable"
	case !reached:
		return "seal"
	}
	return fmt.Sprintf("bridge_%d", status)
}

// call makes one request's Bridge call with its own timeout. reached: the Bridge answered (any status);
// transport: no answer (timeout or network), after which the store's other requests wait for the next sweep.
func (s *Service) call(ctx context.Context, store uuid.UUID, r sqlc.ClaimOneClickUnsubscribesRow) (outcome Outcome, status int, reached, transport bool) {
	raw, err := s.Key.Open(r.Sealed)
	var request notifications.UnsubscribeRequest
	if err != nil || json.Unmarshal(raw, &request) != nil {
		// Sealed for a key Jobs does not hold (a SEALING_KEY rotation without SEALING_KEY_PREVIOUS): not a Bridge
		// attempt; retried, so restoring the previous key recovers it.
		s.Logger.Error("a one-click unsubscribe does not open with SEALING_KEY or SEALING_KEY_PREVIOUS", "store_id", store, "kind", r.Kind)
		return Retry, 0, false, false
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(s.CallTimeout, callTimeout))
	defer cancel()
	if s.resolve != nil {
		return s.resolve(ctx, store, request)
	}
	valid, err := sqlc.New(s.DB).MatchesUnsubscribeOrder(ctx, sqlc.MatchesUnsubscribeOrderParams{OrderID: request.Order, Binding: request.Binding})
	if err != nil {
		return Retry, 0, false, true
	}
	if !valid {
		return Refused, 0, true, false
	}
	return Done, 0, true, false
}

// retry is the state and next attempt of a request without a definitive answer. A pending request becomes failed
// once MinAttempts Bridge answers span Window from the first; a failed one is tried hourly.
func (s *Service) retry(r sqlc.ClaimOneClickUnsubscribesRow, reached bool, status int) (string, time.Time) {
	now := s.Now()
	bridgeAttempts := r.BridgeAttempts
	first := now
	if r.FirstAttemptAt.Valid {
		first = r.FirstAttemptAt.Time
	}
	if reached {
		bridgeAttempts++
	}
	switch {
	case r.State == "failed":
		return "failed", now.Add(FailedEvery)
	case bridgeAttempts >= MinAttempts && now.Sub(first) >= Window:
		// The store and kind, never the token or address; Ops sees the store's failing visits in its job list.
		s.Logger.Warn("one-click unsubscribe failing", "store_id", r.StoreID, "kind", r.Kind, "bridge_attempts", bridgeAttempts, "upstream_status", status)
		return "failed", now.Add(FailedEvery)
	}
	return "pending", now.Add(Backoff(r.Attempts + 1))
}
