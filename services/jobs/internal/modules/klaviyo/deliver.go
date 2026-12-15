// Package klaviyo consumes consented events and dispatches durable River jobs.
package klaviyo

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	provider "tabcommerce.io/platform/klaviyo"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

type Args struct {
	EventID string `json:"event_id"`
}

func (Args) Kind() string { return "klaviyo" }

type Service struct {
	river.WorkerDefaults[Args]
	DB      *pgxpool.Pool
	Queue   *riverqueue.Client
	Key     *sealedbox.PrivateKey
	Client  provider.Client
	StoreID uuid.UUID
}
type envelope struct {
	ID        uuid.UUID
	StoreID   uuid.UUID `json:"store_id"`
	Evaluated bool      `json:"klaviyo_evaluated"`
	Origin    string
	Type      string
	Time      time.Time
	Resource  struct {
		ID, Kind string
		ParentID string `json:"parent_id"`
	}
}

type orderSnapshot struct {
	provider.OrderFacts
	Email      string    `json:"email"`
	OrderID    int64     `json:"order_id"`
	OccurredAt time.Time `json:"occurred_at"`
}

func nativeOrder(topic string) bool {
	return topic == "order.created" || topic == "order.paid" || topic == "order.fulfilled"
}

func (s *Service) Consume(ctx context.Context, raw []byte) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var e envelope
		if err := json.Unmarshal(raw, &e); err != nil {
			return eventquarantine.Malformed(err)
		}
		if e.Evaluated && (platformevents.KlaviyoTopic(e.Type) || e.Type == "klaviyo.delivery_requested") && e.Origin == "platform" && e.StoreID == s.StoreID && e.ID != uuid.Nil {
			if _, err := sqlc.New(tx).KlaviyoDueAt(ctx, e.ID.String()); errors.Is(err, pgx.ErrNoRows) {
				return nil
			} else if err != nil {
				return err
			}
			return s.schedule(ctx, tx, e.ID.String())
		}
		return s.enqueue(ctx, tx, raw, true)
	})
}

// EnqueueTx records the decision in the publishing transaction. Once the bus
// message commits, Consume schedules accepted rows using the Jobs role.
func (s *Service) EnqueueTx(ctx context.Context, tx pgx.Tx, raw []byte) error {
	return s.enqueue(ctx, tx, raw, false)
}
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, raw []byte, schedule bool) error {
	var e envelope
	if json.Unmarshal(raw, &e) != nil {
		return eventquarantine.Malformed(errors.New("invalid Klaviyo event"))
	}
	if e.Origin != "platform" || !platformevents.KlaviyoTopic(e.Type) || nativeOrder(e.Type) {
		return nil
	}
	id, err := strconv.ParseInt(e.Resource.ID, 10, 64)
	if err != nil || id <= 0 || e.Time.IsZero() || e.ID == uuid.Nil || e.StoreID == uuid.Nil || e.StoreID != s.StoreID {
		return eventquarantine.Malformed(errors.New("invalid Klaviyo event identity"))
	}
	q := sqlc.New(tx)
	if err = q.ReadLockKlaviyoSettings(ctx); err != nil {
		return err
	}
	var purchase *orderSnapshot
	var email string
	var subscription int64
	customer := id
	switch {
	case strings.HasPrefix(e.Type, "order."):
		order, err := q.KlaviyoOrderCustomer(ctx, sqlc.KlaviyoOrderCustomerParams{OrderID: id, EventID: e.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		customer = order.Customer
		purchase = &orderSnapshot{
			OrderID: id, OccurredAt: e.Time,
			OrderFacts: provider.OrderFacts{Number: order.Number, Total: order.Total, Currency: order.Currency},
		}
	case !strings.HasPrefix(e.Type, "customer."):
		if e.Resource.Kind != "subscribed_product" {
			return nil
		}
		sub, err := strconv.ParseInt(e.Resource.ParentID, 10, 64)
		if err != nil || sub <= 0 {
			return nil
		}
		subscriber, err := q.KlaviyoSubscriber(ctx, sub)
		email, customer, subscription = subscriber.Email, subscriber.Customer, sub
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if subscription == 0 {
		email, err = q.KlaviyoRecipient(ctx, customer)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	var body []byte
	if purchase != nil {
		purchase.Email = email
		body, err = json.Marshal(purchase)
	} else {
		_, body, err = provider.Map(e.Type, e.ID.String(), email, id, e.Time, nil)
	}
	if err != nil {
		return err
	}
	n, err := q.EnqueueKlaviyo(ctx, sqlc.EnqueueKlaviyoParams{EventID: e.ID.String(), Customer: customer, Subscription: subscription, Kind: e.Type, Payload: body})
	if err != nil || n == 0 || !schedule {
		return err
	}
	return s.schedule(ctx, tx, e.ID.String())
}
func (s *Service) schedule(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := s.Queue.InsertTx(ctx, tx, Args{id}, &river.InsertOpts{MaxAttempts: 100, UniqueOpts: river.UniqueOpts{ByArgs: true}})
	return err
}
func (s *Service) Work(ctx context.Context, job *river.Job[Args]) error {
	q := sqlc.New(s.DB)
	row, err := q.ClaimKlaviyo(ctx, job.Args.EventID)
	if errors.Is(err, pgx.ErrNoRows) {
		due, err := q.KlaviyoDueAt(ctx, job.Args.EventID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return river.JobSnooze(max(time.Second, time.Until(due)))
	}
	if err != nil {
		return err
	}
	body := row.Payload
	if strings.HasPrefix(row.Kind, "order.") {
		var snapshot orderSnapshot
		if err := json.Unmarshal(body, &snapshot); err != nil {
			return err
		}
		_, body, err = provider.Map(row.Kind, row.EventID, snapshot.Email, snapshot.OrderID, snapshot.OccurredAt, &snapshot.OrderFacts)
		if err != nil {
			return err
		}
	}
	now := time.Now()
	result := sqlc.FinishKlaviyoParams{EventID: row.EventID, Attempts: row.Attempts, Status: "delivered", NextAttemptAt: now}
	key, err := s.Key.Open(row.SealedApiKey)
	if err != nil {
		result.Status = "dead"
		result.Reason = "key_unavailable"
	} else {
		err = s.Client.Send(ctx, string(key), row.Kind, body)
		clear(key)
		if err != nil {
			result.Status = "retrying"
			result.Reason = "network"
			if errors.Is(err, provider.ErrTimeout) {
				result.Reason = "timeout"
			}
			result.NextAttemptAt = now.Add(time.Second << min(row.Attempts, 12))
			var fail *provider.Failure
			if errors.As(err, &fail) {
				result.Reason = "http_" + strconv.Itoa(fail.Status)
				if fail.Status != 429 && fail.Status < 500 {
					result.Status = "dead"
				}
				if fail.RetryAt.After(result.NextAttemptAt) {
					result.NextAttemptAt = fail.RetryAt
				}
			}
			if result.Status == "retrying" && row.Attempts >= 12 {
				result.Reason = "attempts_exhausted"
				result.Status = "dead"
			}
		}
	}
	if err = q.FinishKlaviyo(ctx, result); err != nil {
		return err
	}
	if result.Status == "retrying" {
		return river.JobSnooze(max(time.Second, time.Until(result.NextAttemptAt)))
	}
	return nil
}
func (s *Service) Prune(ctx context.Context) error {
	for {
		n, err := sqlc.New(s.DB).PruneKlaviyo(ctx)
		if err != nil || n < 1000 {
			return err
		}
	}
}
