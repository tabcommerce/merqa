package postgres

import (
	"context"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// DB accepts both a pool and a transaction. On a transaction Begin creates a
// savepoint, so a group of ordinary Admin writes can commit atomically.
type DB interface {
	sqlc.DBTX
	Begin(context.Context) (pgx.Tx, error)
}
