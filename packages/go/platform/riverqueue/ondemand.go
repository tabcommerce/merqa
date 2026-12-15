package riverqueue

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/enginemetrics"
)

// OnDemand owns the lifecycle of the worker client. Insert APIs work throughout.
// Turn is serialized by its scheduler registration.
type OnDemand struct {
	db         *pgxpool.Pool
	client     *Client
	idle       time.Duration
	emptySince time.Time
	running    bool
}

func NewOnDemand(db *pgxpool.Pool, client *Client) *OnDemand {
	return &OnDemand{db: db, client: client, idle: time.Minute}
}

func (o *OnDemand) Turn(ctx context.Context) (time.Time, error) {
	var deadline, oldest *time.Time
	err := o.db.QueryRow(ctx, `SELECT
 min(CASE WHEN state IN ('available','running') THEN now() ELSE scheduled_at END),
 min(scheduled_at) FILTER (WHERE scheduled_at <= now())
 FROM river_job WHERE state IN ('available','running','scheduled','retryable')`).Scan(&deadline, &oldest)
	if err != nil {
		return time.Time{}, err
	}
	now := time.Now()
	var due time.Time
	if deadline != nil {
		due = *deadline
	}
	if metrics := enginemetrics.FromContext(ctx); metrics != nil {
		var scheduled time.Time
		if oldest != nil {
			scheduled = *oldest
		}
		metrics.Queue(scheduled, now)
	}
	if !due.IsZero() && !due.After(now) {
		o.emptySince = time.Time{}
		if !o.running {
			if err := o.client.Start(ctx); err != nil {
				return time.Time{}, err
			}
			o.running = true
		}
		return now.Add(time.Second), nil
	}
	if o.running {
		if o.emptySince.IsZero() {
			o.emptySince = now
		}
		stopAt := o.emptySince.Add(o.idle)
		if now.Before(stopAt) {
			if due.IsZero() || stopAt.Before(due) {
				due = stopAt
			}
			return due, nil
		}
		if err := o.client.Stop(ctx); err != nil {
			return time.Time{}, err
		}
		o.running = false
	}
	return due, nil
}
