package storeidentity

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
)

// RequireOpen is the offline restore fence. The target starts serving and
// dispatching only after the owner has checked it with store open.
func RequireOpen(ctx context.Context, db *pgxpool.Pool) error {
	var open bool
	if err := db.QueryRow(ctx, "SELECT public.store_is_open()").Scan(&open); err != nil {
		return err
	}
	if !open {
		return errors.New("store is quarantined: run store open after validating the restore")
	}
	return nil
}
