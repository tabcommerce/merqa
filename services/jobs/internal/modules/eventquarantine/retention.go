package eventquarantine

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

// Keep is how long a quarantined event is recorded.
const Keep = 30 * 24 * time.Hour

const (
	defaultBatch = 1000
	// maxBatches bounds one run; the next run continues.
	maxBatches = 100
)

// Pruner keeps event_quarantine within Keep and tells operators what it holds: an "event quarantine"
// warning per consumer with rows left (there is no Ops view of the event pipeline).
type Pruner struct {
	DB     *pgxpool.Pool
	Logger *slog.Logger
	Now    func() time.Time
	// Batch is the rows per statement; 0 means the default.
	Batch int32
}

// Run deletes expired rows in short bounded statements, then reports the count per consumer.
func (p *Pruner) Run(ctx context.Context) {
	batch := p.Batch
	if batch <= 0 {
		batch = defaultBatch
	}
	q := sqlc.New(p.DB)
	cutoff := p.Now().Add(-Keep)
	var deleted int64
	for round := 1; ; round++ {
		if ctx.Err() != nil {
			return
		}
		n, err := q.PruneEventQuarantine(ctx, sqlc.PruneEventQuarantineParams{Before: cutoff, MaxRows: batch})
		deleted += n
		if err != nil {
			p.Logger.Error("event quarantine retention failed", "error", err, "deleted", deleted)
			return
		}
		if n < int64(batch) || round >= maxBatches {
			break
		}
	}
	held, err := q.CountEventQuarantine(ctx)
	if err != nil {
		p.Logger.Error("event quarantine retention failed", "error", err, "deleted", deleted)
		return
	}
	for _, h := range held {
		p.Logger.Warn("event quarantine", "consumer", h.Consumer, "count", h.Count, "deleted", deleted)
	}
}
