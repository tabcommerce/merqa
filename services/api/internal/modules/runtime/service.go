// Package runtime applies a store's runtime (shipping.md "Runtime copy and delivery"): what the store
// serves is compiled from its own rows in PostgreSQL. The modules that own those rows (shipping options,
// markets) advance store_runtime.revision in the transaction of each change and then call Deliver, which
// derives the storefront market directory of that revision from the markets document and marks the revision
// applied (market-inheritance.md "Directory"). Nothing leaves the database: there is no site to post to.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/storefront/data"
)

type Deps struct {
	DB     *pgxpool.Pool
	Logger *slog.Logger
}

type Service struct{ deps Deps }

func New(d Deps) *Service { return &Service{deps: d} }

// Deliver applies the store's runtime at its current revision: the storefront market directory is derived
// from the markets document read with that revision, and stored with the revision marked applied. An older
// derivation that finishes late never replaces a newer one (RecordRuntimeDelivery). A store that never
// saved anything (revision 0) has nothing to apply. A failure is logged and returned and leaves the store
// pending; the next change or read applies it, so callers that just saved may ignore the error.
func (s *Service) Deliver(ctx context.Context, store uuid.UUID) error {
	q := sqlc.New(s.deps.DB)
	row, err := q.GetRuntimeMarkets(ctx)
	if err != nil {
		s.log().Error("reading the runtime to apply failed", "store_id", store, "error", err)
		return err
	}
	if row.Revision == 0 {
		return nil
	}
	directory, err := storedDirectory(row.Markets)
	if err != nil {
		s.log().Warn("runtime not applied", "store_id", store, "revision", row.Revision, "reason", err.Error())
		return err
	}
	if err := q.RecordRuntimeDelivery(context.WithoutCancel(ctx), sqlc.RecordRuntimeDeliveryParams{Revision: row.Revision, Directory: directory}); err != nil {
		s.log().Error("recording the applied runtime failed", "store_id", store, "revision", row.Revision, "error", err)
		return err
	}
	return nil
}

// Settle applies the store's runtime when a change made elsewhere (the hourly FX sync, which advances the
// revision without calling Deliver) left it pending, and reports whether it did. Readers that show the
// pending state or need the directory at the current revision call it first.
func (s *Service) Settle(ctx context.Context, store uuid.UUID) (bool, error) {
	row, err := sqlc.New(s.deps.DB).GetRuntimeMarkets(ctx)
	if err != nil {
		return false, err
	}
	if row.Revision == 0 || (row.DeliveredRevision >= row.Revision && row.DirectoryRevision >= row.Revision) {
		return false, nil
	}
	return true, s.Deliver(ctx, store)
}

// storedDirectory is the directory of a markets document in the shape store_runtime.directory holds.
func storedDirectory(markets []byte) ([]byte, error) {
	dir, err := BuildDirectory(markets)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(dir)
	if err != nil {
		return nil, err
	}
	if len(raw) > data.MaxMarketDirectoryBytes {
		return nil, errors.New("the market directory is too large")
	}
	return raw, nil
}

// Directory is the storefront market directory last derived for the store (market-inheritance.md
// "Directory"); empty before its runtime was first applied.
func (s *Service) Directory(ctx context.Context, store uuid.UUID) (*data.MarketDirectory, error) {
	raw, err := sqlc.New(s.deps.DB).GetMarketDirectory(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	dir := &data.MarketDirectory{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, dir); err != nil {
			return nil, fmt.Errorf("stored market directory: %w", err)
		}
	}
	return dir, nil
}

func (s *Service) log() *slog.Logger {
	if s.deps.Logger != nil {
		return s.deps.Logger
	}
	return slog.Default()
}
