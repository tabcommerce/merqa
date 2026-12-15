// Package enrollment maintains app feature observations for each store.
package enrollment

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type Service struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

// Run enrolls the stores that are not yet enrolled, in one transaction.
func (s Service) Run(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		stores, err := q.UnenrolledStores(ctx)
		if err != nil || len(stores) == 0 {
			return err
		}
		return q.RecordStoreFeatures(ctx, sqlc.RecordStoreFeaturesParams{StoreIds: stores, ObservedAt: s.Now()})
	})
}
