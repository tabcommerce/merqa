// Package eventquarantine runs a consumer group of the platform event bus and keeps the events it can
// never process out of the group's way (docs/plan/2026-11-27-app-event-delivery-fairness.md). The bus
// is an ordered log with one cursor per group: an event that is never acknowledged holds every later
// event of every store. An event that fails deterministically is written to event_quarantine and
// acknowledged; every other failure is retried, as before.
package eventquarantine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/eventbus"
)

// The deterministic classes: nothing about the event or this consumer's writes of it changes on retry.
const (
	// ClassMalformed: the consumer cannot read the payload (it said so with Malformed).
	ClassMalformed = "malformed_payload"
	// ClassInvalidData: PostgreSQL refused a value of the event (SQLSTATE class 22, data exception).
	ClassInvalidData = "invalid_data"
	// ClassConstraint: the event's writes break a constraint (SQLSTATE class 23, integrity violation).
	ClassConstraint = "constraint_violation"
)

// MaxStreak is how many events in a row, with no success between them, a consumer quarantines before
// it retries instead: a run of different events that all fail "deterministically" points at the
// consumer's code or the schema, and holding the group is then safer than skipping every event.
const MaxStreak = 10

// HandleTimeout bounds a single event handler invocation while Watermill holds its subscription
// transaction idle, keeping well below platformdb.DefaultIdleInTransactionTimeout (60s).
const HandleTimeout = 45 * time.Second

type malformed struct{ err error }

func (m malformed) Error() string { return "malformed event: " + m.err.Error() }
func (m malformed) Unwrap() error { return m.err }

// Malformed marks err as the payload's fault: the consumer cannot read this event and never will.
func Malformed(err error) error { return malformed{err} }

// Class is why err can never succeed for its event, or "" when it may (retried). A cancelled or expired
// context is always "", whatever else err carries: the failure may be the deadline's.
func Class(err error) string {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ""
	}
	if errors.As(err, new(malformed)) {
		return ClassMalformed
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch {
		case strings.HasPrefix(pg.Code, "22"):
			return ClassInvalidData
		case strings.HasPrefix(pg.Code, "23"):
			return ClassConstraint
		}
	}
	// Connections (08), serialization and deadlocks (40), resources (53), cancellation and shutdown (57),
	// a missing table or column (42: a deploy or migration in progress), anything unmarked.
	return ""
}

// Consumer is one consumer group's subscription. Its fields are set once; Run is called once.
type Consumer struct {
	DB *pgxpool.Pool
	// Topic is the bus topic; empty means eventbus.Topic.
	Topic string
	// Group is the consumer group, the name in platformevents.
	Group   string
	Logger  *slog.Logger
	Now     func() time.Time
	Consume func(ctx context.Context, payload []byte) error
	// Superseded, when set, says whether a later event about the same subject as this one has been
	// processed, so that replaying it (Replayer) would apply an older state over a newer one. Groups
	// whose effects do not depend on order leave it nil.
	Superseded func(ctx context.Context, eventID string) (bool, error)

	// streak counts quarantines since the last success. Run handles one message at a time.
	streak        int
	handleTimeout time.Duration
}

// Run consumes the group's messages in order until ctx ends.
func (c *Consumer) Run(ctx context.Context) error {
	topic := c.Topic
	if topic == "" {
		topic = eventbus.Topic
	}
	subscriber, err := eventbus.Subscriber(c.DB, topic, c.Group, c.logger())
	if err != nil {
		return err
	}
	defer subscriber.Close()
	messages, err := subscriber.Subscribe(ctx, topic)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-messages:
			if !ok {
				if ctx.Err() != nil {
					return nil
				}
				return errors.New(c.Group + " event subscription closed")
			}
			if c.handle(ctx, msg.UUID, msg.Payload) {
				msg.Ack()
			} else {
				msg.Nack()
			}
		}
	}
}

// handle processes one event and says whether it is done: processed, or quarantined.
func (c *Consumer) handle(ctx context.Context, id string, payload []byte) bool {
	bound := c.handleTimeout
	if bound <= 0 {
		bound = HandleTimeout
	}
	callCtx, cancelCall := context.WithTimeout(ctx, bound)
	err := c.Consume(callCtx, payload)
	cancelCall()
	if err == nil {
		c.streak = 0
		return true
	}
	class := Class(err)
	if class == "" || c.streak >= MaxStreak {
		c.logger().Error("event consumer failed", "consumer", c.Group, "event_id", id, "error", err, "class", class, "quarantine_suspended", class != "")
		return false
	}
	store := storeOf(payload)
	digest := sha256.Sum256(payload)
	// The record outlives the event's handling: written even if ctx is ending, within its own bound.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, qerr := sqlc.New(c.DB).QuarantineEvent(saveCtx, sqlc.QuarantineEventParams{Consumer: c.Group, EventID: bounded(id, 100, "unknown"), StoreID: store,
		Class: class, Error: bounded(err.Error(), 300, class), PayloadSha256: digest[:], Now: c.now()}); qerr != nil {
		c.logger().Error("event consumer failed", "consumer", c.Group, "event_id", id, "error", err, "class", class, "quarantine_error", qerr)
		return false
	}
	c.streak++
	c.logger().Error("event quarantined", "consumer", c.Group, "event_id", id, "store_id", store, "class", class, "error", err)
	return true
}

// storeOf is the store a payload names, if it can be read.
func storeOf(payload []byte) pgtype.UUID {
	var head struct {
		StoreID uuid.UUID `json:"store_id"`
	}
	if json.Unmarshal(payload, &head) != nil || head.StoreID == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: head.StoreID, Valid: true}
}

// bounded makes text storable: valid UTF-8 without control characters (PostgreSQL text refuses NUL), at
// most max characters, never empty.
func bounded(text string, max int, empty string) string {
	out := make([]rune, 0, min(len(text), max))
	for _, r := range strings.ToValidUTF8(text, "?") {
		if len(out) == max {
			break
		}
		if r == unicode.ReplacementChar || unicode.IsControl(r) {
			r = '?'
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return empty
	}
	return string(out)
}

func (c *Consumer) logger() *slog.Logger {
	if c.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.Logger
}

func (c *Consumer) now() time.Time {
	if c.Now == nil {
		return time.Now().UTC()
	}
	return c.Now().UTC()
}
