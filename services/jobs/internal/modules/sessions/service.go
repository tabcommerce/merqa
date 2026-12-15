// Package sessions drains first-party session counts into the enrolled store's
// PG aggregates or, for a legacy store, its Woo (packages/contracts/analytics.md).
package sessions

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

const (
	bucket = 15 * time.Minute
	// settle leaves late flushes (every 30 s per Storefront instance) time to
	// land before a bucket is sent.
	settle    = 2 * time.Minute
	retention = 30 * 24 * time.Hour
	batchRows = 2000
)

type Service struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

// Expire drops counts still undelivered after the retention window and
// records them per store and day, for every store at once.
func (s *Service) Expire(ctx context.Context) error {
	cutoff := s.Now().Add(-retention)
	return sqlc.New(s.DB).ExpireSessionBuffer(ctx, pgtype.Timestamptz{Time: cutoff, Valid: true})
}

// RunPG moves one batch atomically into PG. A failed move leaves it frozen
// for another PG attempt; this path has no Bridge target.
func (s *Service) RunPG(ctx context.Context, store uuid.UUID) error {
	batch, err := s.nextBatch(ctx, store, true)
	if err != nil || batch == uuid.Nil {
		return err
	}
	return sqlc.New(s.DB).MoveAnalyticsSessionBatch(ctx, pgtype.UUID{Bytes: batch, Valid: true})
}

// nextBatch resumes the oldest frozen batch, without letting a config change
// deliver it to the other sink or claim newer work around it.
func (s *Service) nextBatch(ctx context.Context, store uuid.UUID, deliverToPG bool) (uuid.UUID, error) {
	q := sqlc.New(s.DB)
	claimed, err := q.ClaimedSessionBatch(ctx)
	if err == nil {
		if claimed.DeliverToPg != deliverToPG {
			return uuid.Nil, errors.New("session batch is frozen for the other sink; drain before switching")
		}
		return claimed.BatchID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, err
	}
	n, batch, err := s.claim(ctx, store, deliverToPG)
	if err != nil || n == 0 {
		return uuid.Nil, err
	}
	return batch, nil
}

// claim freezes the store's settled open rows into a new batch for one sink.
// One batch (2,000 rows) per store per tick drains up to 576k rows a day.
func (s *Service) claim(ctx context.Context, store uuid.UUID, deliverToPG bool) (int64, uuid.UUID, error) {
	now := s.Now()
	batch := uuid.New()
	n, err := sqlc.New(s.DB).ClaimSessionBatch(ctx, sqlc.ClaimSessionBatchParams{BatchID: batch, ClaimedAt: pgtype.Timestamptz{Time: now, Valid: true}, ClosedBefore: pgtype.Timestamptz{Time: now.Add(-bucket - settle), Valid: true}, MaxRows: batchRows, DeliverToPg: deliverToPG})
	return n, batch, err
}
