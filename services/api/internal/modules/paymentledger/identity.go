package paymentledger

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/storeidentity"
)

// Signed commands and provider identifiers refer to the identity of this database.
func verifyIdentity(ctx context.Context, db *pgxpool.Pool, store uuid.UUID, mismatch error) error {
	_, err := storeidentity.Load(ctx, db, store.String())
	if errors.Is(err, storeidentity.ErrIdentity) {
		return mismatch
	}
	return err
}
