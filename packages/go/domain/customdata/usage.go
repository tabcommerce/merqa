package customdata

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/customdata/internal/registrydb"
)

// ApplyUsage records signed logical deltas of the store's custom data in the caller's write transaction. The caller has already checked its own idempotency
// receipt or expected revision, and rolls the transaction back on error. The instance sets no
// allowance: the ledger is what the store's export and erasure account against.
func ApplyUsage(ctx context.Context, tx pgx.Tx, rows, bytes int64) error {
	if rows == 0 && bytes == 0 {
		return nil
	}
	q := registrydb.New(tx)
	if err := q.EnsureExtensionUsage(ctx); err != nil {
		return err
	}
	used, err := q.LockExtensionUsage(ctx)
	if err != nil {
		return err
	}
	if rows < -used.UsedRows || bytes < -used.UsedBytes {
		return errors.New("extension usage release exceeds allocation")
	}
	return q.WriteExtensionUsage(ctx, registrydb.WriteExtensionUsageParams{UsedRows: used.UsedRows + rows, UsedBytes: used.UsedBytes + bytes})
}
