// Package notifications consumes platform events and delivers Liquid email through River.
package notifications

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"log/slog"
	"strconv"
	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
	"time"
)

type Deps struct {
	AdminOrigin string
	Key         *sealedbox.PrivateKey
	Sender      *email.Client
	DB          *pgxpool.Pool
	Queue       *riverqueue.Client
	Logger      *slog.Logger
}

// A store's burst of emails (a bulk order import) must not hold back every other store's: River works the
// queue by priority first, so once a store has BurstAfter emails waiting, its further jobs are inserted at
// burstPriority, behind every store with fewer. A store with a few orders at once is never deferred.
// BurstAfter is half the queue's workers in one process (schedule.NotificationWorkers).
const (
	BurstAfter    = 4
	burstPriority = 2
)

type Service struct {
	river.WorkerDefaults[domain.JobArgs]
	deps Deps
}

func New(d Deps) *Service                                           { return &Service{deps: d} }
func (s *Service) SetQueue(q *riverqueue.Client)                    { s.deps.Queue = q }
func (s *Service) Timeout(*river.Job[domain.JobArgs]) time.Duration { return time.Minute }

// Consume acknowledges only after the consumer receipt, delivery and River job commit together.
func (s *Service) Consume(ctx context.Context, raw []byte) error {
	var event struct {
		ID       uuid.UUID `json:"id"`
		StoreID  uuid.UUID `json:"store_id"`
		Type     string    `json:"type"`
		Origin   string    `json:"origin"`
		Resource struct {
			RefundID string `json:"refund_id"`
			Kind     string `json:"kind"`
			ID       string `json:"id"`
			ParentID string `json:"parent_id"`
		} `json:"resource"`
		Changes struct {
			Template string `json:"template"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		return eventquarantine.Malformed(err)
	}
	native := platformevents.OrderMailTemplate(platformevents.Event{Type: event.Type, Kind: event.Resource.Kind, Origin: event.Origin})
	if native != "" {
		event.Changes.Template = native
	}
	if event.Changes.Template == "" {
		return nil
	}
	if _, ok := domain.Default(event.Changes.Template); !ok {
		return nil // This consumer does not own that notification type.
	}
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	n, err := q.ConsumeNotificationEvent(ctx, sqlc.ConsumeNotificationEventParams{EventID: event.ID, ExpectedIdentity: event.StoreID})
	if err != nil {
		return err
	}
	if n == 0 {
		return tx.Commit(ctx)
	}
	var orderID int64
	if (native != "" || event.Type == "email.requested") && domain.OrderTemplate(event.Changes.Template) {
		var id string
		switch event.Resource.Kind {
		case "order":
			id = event.Resource.ID
		case "withdrawal":
			id = event.Resource.ParentID
		}
		if n, err := strconv.ParseInt(id, 10, 64); err == nil && n > 0 {
			orderID = n
		}
	}
	refundID, _ := strconv.ParseInt(event.Resource.RefundID, 10, 64)
	if err = q.InsertNotificationDelivery(ctx, sqlc.InsertNotificationDeliveryParams{EventID: event.ID, Template: event.Changes.Template, OrderID: orderID, RefundID: refundID}); err != nil {
		return err
	}
	// Counts the delivery just inserted: it is the store's BurstAfter+1-th waiting email or later.
	waiting, err := q.CountWaitingNotifications(ctx, BurstAfter+1)
	if err != nil {
		return err
	}
	opts := &river.InsertOpts{Queue: "notifications", MaxAttempts: 25}
	if waiting > BurstAfter {
		opts.Priority = burstPriority
	}
	if _, err = s.deps.Queue.InsertTx(ctx, tx, domain.JobArgs{StoreID: event.StoreID, EventID: event.ID}, opts); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Consumer is the notifications consumer group: its handler, and for a replay of a quarantined event
// the order guard (Superseded).
func (s *Service) Consumer() *eventquarantine.Consumer {
	return &eventquarantine.Consumer{DB: s.deps.DB, Group: platformevents.Notifications.Name, Logger: s.deps.Logger, Consume: s.Consume,
		Superseded: func(ctx context.Context, event string) (bool, error) {
			return Superseded(ctx, s.deps.DB, eventbus.Topic, event)
		}}
}

// Run consumes the bus as the notifications consumer group until ctx ends; an event it can never
// enqueue is quarantined (eventquarantine).
func (s *Service) Run(ctx context.Context) error { return s.Consumer().Run(ctx) }

// Superseded says whether this group has processed a later email event about the same resource of the
// same store (store_id, resource kind and ID) than the event. The group consumes in log order, so only a
// replay can send an email late; sending it after a newer one (order processing after order completed)
// would tell the customer something that is no longer true, so such a replay is refused. The later
// events come from the event log (the event is in it, or there is nothing to replay); this group
// leaves a receipt only for the email events it queued.
func Superseded(ctx context.Context, db *pgxpool.Pool, topic, event string) (bool, error) {
	raw, later, err := eventbus.LaterAboutSameResource(ctx, db, topic, event)
	if err != nil || len(later) == 0 {
		return false, err
	}
	store, err := uuid.Parse(raw)
	if err != nil {
		return false, nil
	}
	q := sqlc.New(db)
	exists, err := q.NotificationStoreExists(ctx, store)
	if !exists || err != nil {
		return false, err
	}
	ids := make([]uuid.UUID, 0, len(later))
	for _, id := range later {
		if parsed, err := uuid.Parse(id); err == nil {
			ids = append(ids, parsed)
		}
	}
	return q.NotificationProcessedAny(ctx, ids)
}
