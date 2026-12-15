package inventoryops

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
)

// CountReview is one owner's stock as a merchant reviewed it, or as a command found it under its locks.
// Version is uuid.Nil for an owner that tracks no stock. Balances is keyed by location, 0 being
// Unassigned; Quantity is their sum, the owner total.
type CountReview struct {
	Store, Version uuid.UUID
	Owner          int64
	Quantity       int64
	Balances       map[int64]int64
}

// reviewVersion is the token a write must hand back. It covers the owner total as well as the owner
// version: a sale changes the total without touching the version.
func reviewVersion(r CountReview) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("count/v1/%s/%x/%d/%s/%d", r.Store, nativesource.OriginKey(r.Store), r.Owner, r.Version, r.Quantity))))
}

func (r *CountReview) add(location, quantity int64) {
	r.Balances[location] = quantity
	r.Quantity += quantity
}

// Observe reads the owner's version and balances in one statement, without locks.
func (e NamedCommands) Observe(ctx context.Context, store uuid.UUID, owner int64) (CountReview, error) {
	out := CountReview{Store: store, Owner: owner, Balances: map[int64]int64{}}
	rows, err := sqlc.New(e.DB).NamedStockReview(ctx, owner)
	if err != nil {
		return CountReview{}, err
	}
	for _, row := range rows {
		out.Version = row.Version
		if row.LocationID.Valid {
			out.add(row.LocationID.Int64, row.Quantity.Int64)
		}
	}
	return out, nil
}

// lock takes the owner's row and then its balances for the rest of the transaction. An owner without a
// row tracks no stock: pgx.ErrNoRows.
func lock(ctx context.Context, q *sqlc.Queries, store uuid.UUID, owner int64) (CountReview, error) {
	out := CountReview{Store: store, Owner: owner, Balances: map[int64]int64{}}

	var err error
	if out.Version, err = q.LockNamedStockOwner(ctx, owner); err != nil {
		return CountReview{}, err
	}
	rows, err := q.LockNamedOwnerBalances(ctx, owner)
	if err != nil {
		return CountReview{}, err
	}
	for _, row := range rows {
		out.add(row.LocationID, row.Quantity)
	}
	return out, nil
}
