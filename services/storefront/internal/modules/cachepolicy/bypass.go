package cachepolicy

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/storefront/internal/modules/cachepolicy/internal/cachedb"
)

func Backlog(ctx context.Context, db *pgxpool.Pool) (bool, error) {
	return cachedb.New(db).PurgeBacklog(ctx)
}
