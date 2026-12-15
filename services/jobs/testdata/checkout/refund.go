package checkout

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/modules/paymentoutbox"
)

// RecheckRefund delivers one Jobs wake through the production projection and payments client.
func RecheckRefund(ctx context.Context, db *pgxpool.Pool, address string, store, event uuid.UUID, digest, wake string) error {
	drive, err := paymentoutbox.RecheckClient(address, db)
	if err != nil {
		return err
	}
	return drive(ctx, paymentoutbox.Args{StoreID: store, EventID: event, Digest: digest}, wake)
}
