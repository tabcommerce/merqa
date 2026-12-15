// Package metaconversions delivers consenting purchases to the merchant's own dataset.
package metaconversions

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/metagraph"
	"tabcommerce.io/platform/riverqueue"
	"tabcommerce.io/platform/sealedbox"
)

type Args struct {
	StoreID uuid.UUID `json:"store_id"`
	OrderID int64     `json:"order_id"`
}

func (Args) Kind() string { return "meta_purchase" }

type Service struct {
	river.WorkerDefaults[Args]
	// One concurrent purchase per store per Jobs process. The mutex only protects the reservation.
	busy  sync.Map
	DB    *pgxpool.Pool
	Queue *riverqueue.Client
	Key   *sealedbox.PrivateKey
	Graph *metagraph.Client
	Now   func() time.Time
}

func (s *Service) Consume(ctx context.Context, raw []byte) error {
	var e struct {
		ID       uuid.UUID
		StoreID  uuid.UUID `json:"store_id"`
		Type     string
		Time     time.Time
		Resource struct{ Kind, ID string }
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return eventquarantine.Malformed(errors.New("invalid event envelope"))
	}
	if !platformevents.Channels.Wants(platformevents.Event{Type: e.Type, Kind: e.Resource.Kind}) {
		return nil
	}
	order, err := strconv.ParseInt(e.Resource.ID, 10, 64)
	if err != nil || order <= 0 || e.ID == uuid.Nil || e.StoreID == uuid.Nil || e.Time.IsZero() {
		return eventquarantine.Malformed(errors.New("invalid purchase reference"))
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := sqlc.New(tx)
	n, err := q.ConsumeConversion(ctx, sqlc.ConsumeConversionParams{ExpectedIdentity: e.StoreID, EventID: e.ID, OrderID: order, EventTime: e.Time})
	if err != nil {
		return err
	}
	if n > 0 {
		priority := 1
		backlog, err := q.OtherPendingPurchases(ctx, order)
		if err != nil {
			return err
		}
		if backlog {
			priority = 2
		}
		if _, err = s.Queue.InsertTx(ctx, tx, Args{e.StoreID, order}, &river.InsertOpts{Queue: schedule.PurchaseQueue, Priority: priority, MaxAttempts: 100}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Service) Work(ctx context.Context, job *river.Job[Args]) error {
	if _, busy := s.busy.LoadOrStore(job.Args.StoreID, true); busy {
		return river.JobSnooze(5 * time.Second)
	}
	defer s.busy.Delete(job.Args.StoreID)
	delay, err := s.Deliver(ctx, job.Args)
	if err != nil {
		return err
	}
	if delay > 0 {
		return river.JobSnooze(delay)
	}
	return nil
}
func (s *Service) Timeout(*river.Job[Args]) time.Duration { return time.Minute }
func (s *Service) Prune(ctx context.Context) error {
	q := sqlc.New(s.DB)
	if err := q.PruneFunnelDaily(ctx); err != nil {
		return err
	}
	before := s.Now().Add(-30 * 24 * time.Hour)
	for {
		n, err := q.PruneSentPurchases(ctx, before)
		if err != nil || n < 1000 {
			return err
		}
	}
}
