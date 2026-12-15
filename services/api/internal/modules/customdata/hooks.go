package customdata

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ProductFieldHook receives qualified keys after their document write in tx.
// A zero product ID means the definition was deleted.
type ProductFieldHook func(ctx context.Context, tx pgx.Tx, store uuid.UUID, product int64, keys []string) error
