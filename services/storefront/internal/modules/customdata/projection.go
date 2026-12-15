package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

type Projection struct {
	DB        *pgxpool.Pool
	CursorKey *sealedbox.PrivateKey
	Now       func() time.Time
}

type PublicEntry struct {
	ID     int64
	Fields map[string]string
}

// ByHandle reads base text fields after host resolution. The database view
// enforces visibility, and selection further restricts what leaves this module.
func (p Projection) ByHandle(ctx context.Context, store uuid.UUID, typ, handle string, selectKeys []string) (PublicEntry, error) {
	if len(selectKeys) > 100 {
		return PublicEntry{}, errors.New("too many custom fields selected")
	}
	r, err := sqlc.New(p.DB).PublicMetaobjectByHandle(ctx, sqlc.PublicMetaobjectByHandleParams{Type: typ, Handle: handle})
	if err != nil {
		return PublicEntry{}, err
	}
	var fields map[string]string
	if err := json.Unmarshal(r.Fields, &fields); err != nil {
		return PublicEntry{}, err
	}
	entry := PublicEntry{ID: r.ID, Fields: map[string]string{}}
	for _, k := range selectKeys {
		if value, ok := fields[k]; ok {
			entry.Fields[k] = value
		}
	}
	return entry, nil
}

// ReferenceHop selects one field on one source type, including a typed branch
// of a mixed reference. No other fields are read from those targets.
type ReferenceHop struct{ SourceType, Key string }

var ErrQueryBudget = errors.New("custom data query budget exceeded")

// ReferencePath resolves a finite, unpaged selection from a public root. A
// list larger than one window fails closed until cursor support is available.
func (p Projection) ReferencePath(ctx context.Context, store uuid.UUID, typ, handle string, path []ReferenceHop) ([]int64, error) {
	if len(path) == 0 || len(path) > 5 {
		return nil, ErrQueryBudget
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var level []int64
	err := pgx.BeginTxFunc(ctx, p.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		root, err := q.PublicMetaobjectByHandle(ctx, sqlc.PublicMetaobjectByHandleParams{Type: typ, Handle: handle})
		if err != nil {
			return err
		}
		level = []int64{root.ID}
		resources := map[int64]bool{root.ID: true}
		for len(path) > 0 && len(level) > 0 {
			hop := path[0]
			path = path[1:]
			rows, err := q.PublicMetaobjectHop(ctx, sqlc.PublicMetaobjectHopParams{Type: hop.SourceType, Key: hop.Key, Entries: level})
			if err != nil {
				return err
			}
			bySource := make(map[int64][]int64, len(rows))
			for _, row := range rows {
				if len(row.Targets) > 50 {
					return ErrQueryBudget
				}
				bySource[row.EntryID] = row.Targets
			}
			var next []int64
			atHop := map[int64]bool{}
			for _, source := range level {
				for _, id := range bySource[source] {
					if atHop[id] {
						continue
					}
					atHop[id], resources[id] = true, true
					if len(resources) > 500 {
						return ErrQueryBudget
					}
					next = append(next, id)
				}
			}
			level = next
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return level, nil
}
