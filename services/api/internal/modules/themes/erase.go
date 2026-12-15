package themes

import (
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// EraseStore runs in the store deletion transaction. Theme writers share this
// lock so body reuse cannot race collection between blob and manifest writes.
// Shared referenced objects stay eligible for later reads and collection.
func (s *Service) EraseStore(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	q := sqlc.New(tx)
	if _, err := q.LockThemeStore(ctx); err != nil {
		return notFound(err)
	}
	if err := q.LockThemeBodiesForErase(ctx); err != nil {
		return err
	}
	if err := q.EraseThemePublicationPins(ctx); err != nil {
		return err
	}
	if err := q.EraseStoreThemes(ctx); err != nil {
		return err
	}
	return q.EraseUnreferencedThemeBodies(ctx)
}
