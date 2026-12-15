// Package auditretention keeps the audit log within its retention period and rewrites rows
// written before audit summaries (audit R8 K-06): the platform keeps no Woo commerce values.
package auditretention

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// Retention is how long an audit row is kept.
const Retention = 365 * 24 * time.Hour

const (
	defaultBatch = 1000
	// maxBatches bounds one run; the next run continues.
	maxBatches = 200
)

type Service struct {
	DB     *pgxpool.Pool
	Logger *slog.Logger
	Now    func() time.Time
	// Batch is the rows per statement; 0 means the default.
	Batch int32
}

// Run deletes expired rows, then scrubs legacy rows, each in short bounded statements.
func (s *Service) Run(ctx context.Context) {
	batch := s.Batch
	if batch <= 0 {
		batch = defaultBatch
	}
	q := sqlc.New(s.DB)
	cutoff := s.Now().Add(-Retention)
	deleted, err := drain(ctx, batch, func(ctx context.Context) (int64, error) {
		return q.DeleteExpiredAuditEvents(ctx, sqlc.DeleteExpiredAuditEventsParams{Cutoff: pgtype.Timestamptz{Time: cutoff, Valid: true}, MaxRows: batch})
	})
	if err != nil {
		s.Logger.Error("audit retention failed", "error", err, "deleted", deleted)
		return
	}
	scrubbed, err := drain(ctx, batch, func(ctx context.Context) (int64, error) {
		return q.ScrubLegacyAuditEvents(ctx, batch)
	})
	if err != nil {
		s.Logger.Error("audit scrub failed", "error", err, "scrubbed", scrubbed)
		return
	}
	if deleted > 0 || scrubbed > 0 {
		s.Logger.Info("audit retention", "deleted", deleted, "scrubbed", scrubbed)
	}
}

// drain repeats one batch statement until it touches fewer rows than a batch, the run's bound
// is reached or the context ends.
func drain(ctx context.Context, batch int32, step func(context.Context) (int64, error)) (int64, error) {
	var total int64
	for round := 1; ; round++ {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := step(ctx)
		total += n
		if err != nil || n < int64(batch) || round >= maxBatches {
			return total, err
		}
	}
}
