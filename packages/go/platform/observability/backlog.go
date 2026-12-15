package observability

import (
	"context"
	_ "embed"

	"github.com/jackc/pgx/v5"
)

// ponytail: The library-owned Watermill and River tables are intentionally absent from the
// platform SQLc schema. Probe queue heads in delivery order. If a new driver
// changes the cursor or eligibility rules, adapt the query with its migration.
//
//go:embed queue_backlog.sql
var queueBacklog string

type QueueBacklog struct {
	Key        string
	Count      int64
	AgeSeconds int64
}

func ReadQueueBacklog(ctx context.Context, tx pgx.Tx, groups, queues []string) ([]QueueBacklog, error) {
	rows, err := tx.Query(ctx, queueBacklog, groups, queues)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[QueueBacklog])
}
