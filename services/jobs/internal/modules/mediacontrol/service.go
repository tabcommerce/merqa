// Package mediacontrol initializes local media accounting.
package mediacontrol

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
)

type Service struct {
	DB  *pgxpool.Pool
	Now func() time.Time
}

func (s Service) Run(ctx context.Context) error {
	return sqlc.New(s.DB).EnableMerchantMedia(ctx, pgtype.Timestamptz{Time: s.Now(), Valid: true})
}
