// Package customerevents owns the store's customer-event destinations: the Google Tag Manager
// container and Meta Conversions API (packages/contracts/customer-events.md). Meta requests never
// run inside a database transaction: state changes are short transactions around them.
package customerevents

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/integrations/meta"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/sealedbox"
)

var ErrConfig = errors.New("Meta Conversions API is not configured")

type Deps struct {
	DB   *pgxpool.Pool
	Key  *sealedbox.PrivateKey
	Meta *meta.Client
}
type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// serialized runs fn in a short transaction holding the store's Conversions API lock. fn must not call Meta.
func (s *Service) serialized(ctx context.Context, store uuid.UUID, fn func(context.Context, *sqlc.Queries) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := s.deps.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := sqlc.New(tx)
	if err = q.LockMetaConversions(ctx); err != nil {
		return err
	}
	if err = fn(ctx, q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
