package account

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// ChangeWishlist returns the saved IDs in display order. An empty change reads
// the list; a guest merge prepends only IDs that fit, preserving existing IDs.
func (c *Credentials) ChangeWishlist(ctx context.Context, scope CustomerScope, token string, add []int64, remove int64) ([]int64, error) {
	identity, err := c.Resolve(ctx, scope, token)
	if err != nil {
		return nil, err
	}
	var result []int64
	err = pgx.BeginFunc(ctx, c.DB, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		ids, e := q.LockCustomerWishlist(ctx, sqlc.LockCustomerWishlistParams{SourceID: scope.Source, CustomerID: identity.ID, SessionHash: c.digest(scope, "session", token), At: c.now()})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrSignedOut
		}
		if e != nil {
			return e
		}
		kept := slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return id == remove })
		result = make([]int64, 0, 50)
		for _, id := range add {
			if len(result)+len(kept) == 50 {
				break
			}
			if id > 0 && !slices.Contains(kept, id) && !slices.Contains(result, id) {
				result = append(result, id)
			}
		}
		result = append(result, kept...)
		if slices.Equal(ids, result) {
			return nil
		}
		return q.SaveCustomerWishlist(ctx, sqlc.SaveCustomerWishlistParams{SourceID: scope.Source, CustomerID: identity.ID, Wishlist: result})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
