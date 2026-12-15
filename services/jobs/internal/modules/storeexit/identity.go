package storeexit

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type IdentityChange struct {
	Target uuid.UUID
	Apply  func(context.Context, pgx.Tx, uuid.UUID, uuid.UUID) error
}
type identityKey struct{}

func WithIdentityChange(ctx context.Context, change IdentityChange) context.Context {
	return context.WithValue(ctx, identityKey{}, change)
}
