package challenge

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// PostgresReplayGuard shares a nonce ledger across central Storefront replicas.
func PostgresReplayGuard(db sqlc.DBTX) Consume {
	queries := sqlc.New(db)
	return func(ctx context.Context, nonce uuid.UUID, deadline time.Time) (bool, error) {
		_, err := queries.ConsumeStorefrontChallenge(ctx, sqlc.ConsumeStorefrontChallengeParams{Nonce: nonce, ExpiresAt: pgtype.Timestamptz{Time: deadline, Valid: true}})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
}
