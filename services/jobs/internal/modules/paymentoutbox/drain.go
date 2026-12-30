// Package paymentoutbox relays committed ledger facts, not payment commands.
package paymentoutbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/riverqueue"
)

type Args struct {
	StoreID uuid.UUID `json:"store_id"`
	EventID uuid.UUID `json:"event_id"`
	Digest  string    `json:"digest"`
}

func (Args) Kind() string { return "payment_outbox" }

type Service struct {
	restockCursor atomic.Pointer[uuid.UUID]
	river.WorkerDefaults[Args]
	DB interface {
		Begin(context.Context) (pgx.Tx, error)
	}
	Queue  *riverqueue.Client
	Logger *slog.Logger
	// Recheck only wakes the authenticated payment process; never returns a
	// funds decision. It must be idempotent on Args, including on lost replies.
	Recheck func(context.Context, Args, string) error
}

const leaseSeconds = 60

// RetryAfter is an unfinished recheck whose provider named the earliest next
// send. Payments relays it; it is never a funds decision.
type RetryAfter time.Duration

func (RetryAfter) Error() string { return "recheck not complete: the provider asked to wait" }

func (s *Service) Redrive(ctx context.Context, ref Args) (bool, error) {
	var changed int64
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		changed, err = sqlc.New(tx).RedrivePaymentFact(ctx, sqlc.RedrivePaymentFactParams{ExpectedIdentity: ref.StoreID, EventID: ref.EventID, Digest: ref.Digest})
		return err
	})
	return changed == 1 && err == nil, err
}

// Dispatch takes one scheduling turn, including extending an existing queued job's lease.
func (s *Service) Dispatch(ctx context.Context) (bool, error) {
	var changed int64
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		head, err := q.NextPaymentFact(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ref := Args{head.StoreID, head.EventID, head.Digest}
		id := int64(0)
		if head.State == "queued" {
			job, err := s.Queue.JobGetTx(ctx, tx, head.JobID)
			if err != nil && !errors.Is(err, river.ErrNotFound) {
				return err
			}
			if err == nil && job.State != rivertype.JobStateCompleted && job.State != rivertype.JobStateCancelled && job.State != rivertype.JobStateDiscarded {
				id = head.JobID
			}
		}
		if id == 0 {
			result, err := s.Queue.InsertTx(ctx, tx, ref, &river.InsertOpts{Queue: ref.Kind()})
			if err != nil {
				return err
			}
			id = result.Job.ID
		}
		changed, err = q.EnqueuePaymentFact(ctx, sqlc.EnqueuePaymentFactParams{EventID: ref.EventID, Digest: ref.Digest, Job: id, Seconds: leaseSeconds})
		return err
	})
	return changed == 1 && err == nil, err
}

// Retry inventory only. The payment projection and its witness are immutable.
func (s *Service) reconcileRestock(ctx context.Context) error {
	// Leave the rest of the payment turn available to checkout and ledger work.
	// An individual contended balance cannot monopolize the entire batch.
	batch, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	skipped := make([]uuid.UUID, 0, 16)
	var failures error
	for len(skipped) < cap(skipped) && batch.Err() == nil {
		var command uuid.UUID
		err := pgx.BeginFunc(batch, s.DB, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			if err := q.BoundRestockLockWait(batch); err != nil {
				return err
			}
			params := sqlc.LockRecoverableRestockParams{Skipped: skipped}
			if cursor := s.restockCursor.Load(); cursor != nil {
				params.CursorID = *cursor
			}
			next, err := q.LockRecoverableRestock(batch, params)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			command = next.CommandID
			s.restockCursor.Store(&next.CommandID)
			owners, err := q.ReconcileRefundStock(batch, sqlc.ReconcileRefundStockParams{OrderID: next.OrderID, CommandID: command})
			if err != nil || len(owners) == 0 {
				return err
			}
			return q.PublishJobChanges(batch, sqlc.PublishJobChangesParams{Topic: "inventory.changed", Ids: owners})
		})
		failures = errors.Join(failures, err)
		if command == uuid.Nil {
			break
		}
		skipped = append(skipped, command)
	}
	return failures
}

func (s *Service) Sweep(ctx context.Context) {
	if err := s.reconcileRestock(ctx); err != nil {
		s.Logger.ErrorContext(ctx, "refund stock reconciliation failed", "error", err)
	}

	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		ids, err := q.LockAbandonedProviderOrders(ctx)
		if err != nil || len(ids) == 0 {
			return err
		}
		cancelled, err := q.CancelUnattemptedProviderOrders(ctx, ids)
		if err != nil {
			return err
		}
		return q.PublishJobChanges(ctx, sqlc.PublishJobChangesParams{Topic: "order.cancelled", Ids: cancelled})
	}); err != nil {
		s.Logger.ErrorContext(ctx, "unattempted checkout cancellation failed", "error", err)
	}

	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { _, err := sqlc.New(tx).PublishDueCheckoutAbandonment(ctx); return err }); err != nil {
		s.Logger.ErrorContext(ctx, "checkout abandonment publication failed", "error", err)
	}
	for range 64 {
		changed, err := s.Dispatch(ctx)
		if err != nil {
			s.Logger.ErrorContext(ctx, "payment outbox dispatch failed", "error", err)
			return
		}
		if !changed {
			return
		}
	}
}

func (s *Service) Work(ctx context.Context, job *river.Job[Args]) error {
	ref := job.Args
	wake := uuid.NewString()
	digest := sha256.Sum256([]byte(wake))
	var row sqlc.StartPaymentFactRow
	var previous string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		q := sqlc.New(tx)
		row, err = q.StartPaymentFact(ctx, sqlc.StartPaymentFactParams{ExpectedIdentity: ref.StoreID, EventID: ref.EventID, Digest: ref.Digest, Job: job.ID, Seconds: leaseSeconds, WakeHash: digest[:]})
		if err != nil {
			return err
		}
		previous, err = q.PaymentFactReceipt(ctx, ref.EventID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	state, reason, delay := "done", "", time.Duration(0)
	topic, valid := decodeFact(ref, row.Body)
	switch {
	case !valid || topic != row.Topic:
		state, reason = "quarantined", "invalid_fact"
	case previous != "" && previous != ref.Digest:
		state, reason = "quarantined", "receipt_digest_mismatch"
	case previous == "" && topic == recheck && !row.RecheckResolved:
		// The store's backoff is in FinishPaymentFact; delay is only the floor a
		// provider's Retry-After puts under it, at most a day.
		state = "ready"
		if s.Recheck != nil {
			ioctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			err := s.Recheck(ioctx, ref, wake)
			cancel()
			var wait RetryAfter
			if err == nil {
				state = "done"
			} else if errors.As(err, &wait) {
				delay = min(max(time.Duration(wait), 0), 24*time.Hour)
			}
		}
	}
	// A slow or cancelled external call must not cancel recording its backoff.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var finished string
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		q := sqlc.New(tx)
		finished, err = q.FinishPaymentFact(ctx, sqlc.FinishPaymentFactParams{EventID: ref.EventID, Digest: ref.Digest, Job: job.ID, State: state, Seconds: int32(delay / time.Second)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if finished != "done" || previous == ref.Digest {
			return nil
		}
		if topic == "order.paid" {
			var event struct {
				Time     time.Time
				Resource struct{ ID string }
			}
			if err := json.Unmarshal(row.Body, &event); err != nil {
				return err
			}
			order, err := strconv.ParseInt(event.Resource.ID, 10, 64)
			if err != nil {
				return err
			}
			n, err := q.RecordNativePayment(ctx, sqlc.RecordNativePaymentParams{OrderID: order, EventKey: ref.EventID.String(), PaidAt: pgtype.Timestamptz{Time: event.Time, Valid: true}})
			if err != nil {
				return err
			}
			if n != 1 {
				return errors.New("native paid order missing")
			}
		}
		return q.RecordPaymentFact(ctx, sqlc.RecordPaymentFactParams{EventID: ref.EventID, Digest: ref.Digest})
	})
	if err == nil && finished == "quarantined" {
		if reason == "" {
			reason = "refund_review"
		}
		s.Logger.ErrorContext(ctx, "payment outbox fact quarantined", "store_id", ref.StoreID, "event_id", ref.EventID, "digest", ref.Digest, "reason", reason)
	}
	return err
}
