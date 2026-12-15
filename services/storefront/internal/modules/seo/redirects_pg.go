package seo

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// MissingRouteRedirect is only for a confirmed canonical miss. path is the
// normalized, prefix-stripped path, without query. The catalog reader resolves
// identity to an unprefixed localized URL in the same admitted snapshot (empty
// for unavailable). Page rendering owns the 301, query merge and no-store.
func MissingRouteRedirect(ctx context.Context, q *sqlc.Queries, store uuid.UUID, path, prefix string, visible func(kind string, id int64) (string, error)) (string, error) {
	r, err := q.RedirectCandidate(ctx, path)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil
	case err != nil:
		return "", err
	case r.Kind == "manual":
		if strings.HasPrefix(r.Target, "/") {
			return prefix + r.Target, nil
		}
		return r.Target, nil
	}
	target, err := visible(r.Kind, r.ResourceID)
	if err != nil || target == "" {
		return "", err
	}
	return prefix + target, nil
}
