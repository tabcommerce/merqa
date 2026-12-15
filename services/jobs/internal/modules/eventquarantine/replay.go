package eventquarantine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/eventbus"
)

// How a replay that did not succeed ended (event_quarantine.replay_outcome).
const (
	// OutcomeFailed: the handler failed deterministically again; the row has the new class and error.
	OutcomeFailed = "failed"
	// OutcomeRetryLater: the handler failed in a way that may pass (a transient error); nothing changed.
	OutcomeRetryLater = "retry_later"
	// OutcomeNotInLog: the message has left the event log (kept 7 days); it can never be replayed.
	OutcomeNotInLog = "not_in_log"
	// OutcomeDigestMismatch: the message in the log is not the one that was quarantined.
	OutcomeDigestMismatch = "digest_mismatch"
	// OutcomeSuperseded: a later event about the same subject was processed; replaying this one would
	// apply an older state over it.
	OutcomeSuperseded = "superseded"
)

// replayTimeout bounds one handler run; the handlers only read and write PostgreSQL.
const replayTimeout = 30 * time.Second

// Replayer runs a consumer group's handler again on a quarantined event, for an operator (River job
// event_replay, queued by the Ops API: docs/plan/2026-11-27-app-endpoint-limit-quarantine-replay.md).
//
// The row is locked for the length of the replay, so two replays of one event never run the handler at
// the same time; the handler runs in its own transaction, as it does for the live group, and its own
// receipt (event_consumptions) makes a replay of an event it has in fact applied a no-op. Only the
// original message is replayed: it is read from the event log and must still have the digest the
// quarantine recorded.
type Replayer struct {
	river.WorkerDefaults[platformevents.ReplayArgs]
	DB *pgxpool.Pool
	// Topic is the bus topic; empty means eventbus.Topic.
	Topic string
	// Consumers are this process's consumer groups.
	Consumers []*Consumer
	Logger    *slog.Logger
	Now       func() time.Time
}

func (r *Replayer) Work(ctx context.Context, job *river.Job[platformevents.ReplayArgs]) error {
	args := job.Args
	var consumer *Consumer
	for _, c := range r.Consumers {
		if c.Group == args.Consumer {
			consumer = c
		}
	}
	if consumer == nil {
		return river.JobCancel(fmt.Errorf("consumer group %q does not run in this edition", args.Consumer))
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	row, err := q.LockQuarantinedEvent(ctx, sqlc.LockQuarantinedEventParams{Consumer: args.Consumer, EventID: args.EventID})
	if errors.Is(err, pgx.ErrNoRows) {
		// Replayed already, pruned, or another replay holds it and will finish it.
		return nil
	}
	if err != nil {
		return err
	}
	outcome, class, message := r.replay(ctx, tx, consumer, row)
	if outcome == "" {
		err = q.ForgetQuarantinedEvent(ctx, sqlc.ForgetQuarantinedEventParams{Consumer: args.Consumer, EventID: args.EventID})
	} else {
		err = q.RecordEventReplay(ctx, sqlc.RecordEventReplayParams{Consumer: args.Consumer, EventID: args.EventID, Class: class, Error: message, Outcome: outcome, Now: pgtype.Timestamptz{Time: r.now(), Valid: true}})
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	result := outcome
	if result == "" {
		result = "processed"
	}
	r.logger().Info("event replayed", "consumer", args.Consumer, "event_id", args.EventID, "scope", row.Scope, "outcome", result, "staff_id", args.StaffID)
	return nil
}

// replay runs the handler on the original message: outcome "" when it succeeded, else why not, with
// the class and error the row keeps.
func (r *Replayer) replay(ctx context.Context, tx pgx.Tx, c *Consumer, row sqlc.LockQuarantinedEventRow) (outcome, class, message string) {
	class, message = row.Class, row.Error
	topic := r.Topic
	if topic == "" {
		topic = eventbus.Topic
	}
	messages, err := eventbus.Messages(ctx, tx, topic, []string{row.EventID})
	if err != nil {
		return OutcomeRetryLater, class, message
	}
	payload, ok := messages[row.EventID]
	if !ok {
		return OutcomeNotInLog, class, message
	}
	if digest := sha256.Sum256(payload); !bytes.Equal(digest[:], row.PayloadSha256) {
		return OutcomeDigestMismatch, class, message
	}
	runCtx, cancel := context.WithTimeout(ctx, replayTimeout)
	defer cancel()
	if c.Superseded != nil {
		superseded, err := c.Superseded(runCtx, row.EventID)
		if err != nil {
			return OutcomeRetryLater, class, message
		}
		if superseded {
			return OutcomeSuperseded, class, message
		}
	}
	err = c.Consume(runCtx, payload)
	if err == nil {
		return "", class, message
	}
	if again := Class(err); again != "" {
		return OutcomeFailed, again, bounded(err.Error(), 300, again)
	}
	r.logger().Warn("event replay failed", "consumer", c.Group, "event_id", row.EventID, "error", err)
	return OutcomeRetryLater, class, message
}

func (r *Replayer) logger() *slog.Logger {
	if r.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return r.Logger
}

func (r *Replayer) now() time.Time {
	if r.Now == nil {
		return time.Now().UTC()
	}
	return r.Now().UTC()
}
