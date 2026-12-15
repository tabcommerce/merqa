// Package dataretention prunes platform event receipts, terminal delivery records and spent
// Merqa Host ticket ids.
package dataretention

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

const (
	defaultBatch = 1000
	maxBatches   = 200 // per table per run
)

type Service struct {
	DB     *pgxpool.Pool
	Logger *slog.Logger
	Now    func() time.Time
	Batch  int32
}

func (s *Service) Run(ctx context.Context) {
	batch := s.Batch
	if batch <= 0 {
		batch = defaultBatch
	}
	now := s.Now()
	cutoff := now.Add(-90 * 24 * time.Hour)
	reviewCutoff := now.Add(-180 * 24 * time.Hour)
	q := sqlc.New(s.DB)
	s.purgeApps(ctx, q)
	for _, table := range []struct {
		name  string
		prune func() (int64, error)
	}{
		{"event_receipts", func() (int64, error) {
			return q.PruneEventReceipts(ctx, sqlc.PruneEventReceiptsParams{Cutoff: cutoff, MaxRows: batch})
		}},
		{"event_consumptions", func() (int64, error) {
			return q.PruneEventConsumptions(ctx, sqlc.PruneEventConsumptionsParams{Cutoff: cutoff, MaxRows: batch})
		}},
		{"notification_deliveries", func() (int64, error) {
			return q.PruneNotificationDeliveries(ctx, sqlc.PruneNotificationDeliveriesParams{Cutoff: cutoff, MaxRows: batch})
		}},
		{"review_deliveries", func() (int64, error) {
			return q.PruneReviewDeliveries(ctx, sqlc.PruneReviewDeliveriesParams{Cutoff: reviewCutoff, MaxRows: batch})
		}},
		// A Merqa Host ticket id is kept only until the ticket could no longer sign in (host-sso.md).
		{"host_sso_tickets", func() (int64, error) {
			return q.PruneHostSSOTickets(ctx, sqlc.PruneHostSSOTicketsParams{Cutoff: pgtype.Timestamptz{Time: now, Valid: true}, MaxRows: batch})
		}},
	} {
		var deleted int64
		for range maxBatches {
			if ctx.Err() != nil {
				return
			}
			n, err := table.prune()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				s.Logger.Error("data retention failed", "table", table.name, "deleted", deleted, "error", err)
				break
			}
			deleted += n
			if n < int64(batch) {
				break
			}
		}
		if deleted > 0 {
			s.Logger.Info("data retention", "table", table.name, "deleted", deleted)
		}
	}
}

func (s *Service) purgeApps(ctx context.Context, q *sqlc.Queries) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	// One statement commits a batch of up to 500 documents and releases the graph lock.
	batchesLeft := 2000
	for ctx.Err() == nil && batchesLeft > 0 {
		batchesLeft--
		n, err := q.PurgeAppFields(ctx)
		if err != nil {
			s.Logger.Error("application data retention failed", "error", err)
			return
		}
		if n == 0 {
			return
		}
		if n < 0 {
			s.Logger.Error("application data cleanup overdue")
		}
	}
}
