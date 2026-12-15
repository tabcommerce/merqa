package bootstrap

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/wake"
)

// The scheduler serializes turns. Bound inventory scans on busy stores and
// keep the safety deadline even when an early commit hint is skipped.
func mediaInspection(db *pgxpool.Pool, metrics *enginemetrics.Snapshot, now func() time.Time) func(context.Context) (time.Time, error) {
	var last time.Time
	return func(ctx context.Context) (time.Time, error) {
		at := now()
		if !last.IsZero() && at.Sub(last) < 5*time.Minute {
			return last.Add(wake.SafetyInterval), nil
		}
		last = at
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if bytes, err := sqlc.New(db).MediaObjectBytes(ctx); err == nil {
			metrics.Media(bytes, at)
		}
		// A failed observation must not trigger the scheduler's one-second retry.
		return time.Time{}, nil
	}
}
