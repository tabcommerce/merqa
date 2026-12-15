// Package appdelivery is the consumer of the platform event bus that feeds webhooks, and their sender
// (application-events.md). It fans each wanted event out to the store's active webhooks whose integration
// subscribed to its topic, with the body every subscriber receives, and sends the deliveries signed with
// the webhook's sealed secret, in bounded rounds.
package appdelivery

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
)

type Service struct {
	DB *pgxpool.Pool
	// Sealing opens webhooks' destinations.
	Sealing *sealedbox.PrivateKey
	// HTTP sends deliveries: public HTTPS only, no redirects (publichttp).
	HTTP *http.Client
	// AllowLoopback lets deliveries go to http://127.0.0.1 and http://localhost (development only).
	AllowLoopback bool
	Now           func() time.Time
	Logger        *slog.Logger
	// Concurrency bounds the deliveries a sweep sends at once (default 4).
	Concurrency int
	// Budget bounds how long a sweep claims new batches; 0 means Budget.
	Budget time.Duration

	mu        sync.Mutex
	lastPrune time.Time
	cursor    Cursor
}

// Event is the part of a platform event (platform-events.md "Envelope") the consumer reads.
type Event struct {
	ID       uuid.UUID `json:"id"`
	StoreID  uuid.UUID `json:"store_id"`
	Type     string    `json:"type"`
	Time     time.Time `json:"time"`
	Origin   string    `json:"origin"`
	Resource struct {
		Kind       string   `json:"kind"`
		ID         string   `json:"id"`
		ParentID   string   `json:"parent_id"`
		Collection string   `json:"collection"`
		IDs        []string `json:"ids"`
		RefundID   string   `json:"refund_id"`
	} `json:"resource"`
	Changes map[string]string `json:"changes"`
}

func (s *Service) warn(message string, args ...any) {
	if s.Logger != nil {
		s.Logger.Warn(message, args...)
	}
}

// Consume fans one platform event out to the store's subscribers of its topic
// (application-events.md "Which events are delivered"): one delivery per subscriber with the body they
// receive, written with the consumer's receipt, so a redelivered event adds nothing.
func (s *Service) Consume(ctx context.Context, raw []byte) error {
	var e Event
	if err := json.Unmarshal(raw, &e); err != nil {
		return eventquarantine.Malformed(err)
	}
	if !platformevents.Apps.Wants(platformevents.Event{StoreID: e.StoreID, Type: e.Type, Origin: e.Origin, Kind: e.Resource.Kind, ResourceID: e.Resource.ID, Changes: e.Changes}) {
		return nil // not this consumer's event
	}
	body, bodyErr := storeBody(e)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	// A deleted store records nothing and must not block the consumer group.
	if n, err := q.ConsumeAppEvent(ctx, sqlc.ConsumeAppEventParams{StoreID: e.StoreID, EventID: e.ID}); err != nil || n == 0 {
		return errors.Join(err, tx.Commit(ctx))
	}
	if bodyErr != nil {
		// The store sent an event without the identities its topic needs: nobody could use it.
		s.warn("event without the identities its topic needs", "event_id", e.ID, "type", e.Type)
		return tx.Commit(ctx)
	}
	now := s.Now().UTC()
	applications, err := q.AppEventApplications(ctx)
	if err != nil {
		return err
	}
	custom := sqlc.QueueApplicationEventsParams{EventID: e.ID, Topic: e.Type, Body: string(body), Now: stamp(now), DeadlineAt: stamp(now.Add(Window)), Applications: []uuid.UUID{}, Revisions: []int64{}}
	for _, r := range applications {
		if receives(e.Type, r.Topics) {
			custom.Applications, custom.Revisions = append(custom.Applications, r.ID), append(custom.Revisions, r.Revision)
		}
	}
	if len(custom.Applications) > 0 {
		if err := q.QueueApplicationEvents(ctx, custom); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Consumer is the consumer group (named "apps"). Its fan-out does not depend on order (a delivery tells
// a receiver what changed and the receiver reads the current state: application-events.md), so a replay
// needs no guard.
func (s *Service) Consumer() *eventquarantine.Consumer {
	return &eventquarantine.Consumer{DB: s.DB, Group: platformevents.Apps.Name, Logger: s.Logger, Now: s.Now, Consume: s.Consume}
}

// RunConsumer consumes the bus as the apps consumer group until ctx ends; an event it can never
// process is quarantined (eventquarantine).
func (s *Service) RunConsumer(ctx context.Context) error { return s.Consumer().Run(ctx) }
