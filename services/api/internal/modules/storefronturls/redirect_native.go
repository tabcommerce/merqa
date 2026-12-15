package storefronturls

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// NativeRoutes is the editor's route resolver: what the storefront serves at each path, read in the
// editor's transaction from the store's own products, collections and content. Every path has an answer.
func NativeRoutes(ctx context.Context, tx pgx.Tx, s RedirectScope, paths []string) (map[string]RouteUse, error) {
	rows, err := sqlc.New(tx).NativeRedirectRoutes(ctx, paths)
	if err != nil {
		return nil, err
	}
	out := make(map[string]RouteUse, len(rows))
	for _, r := range rows {
		switch r.RouteUse {
		case "canonical":
			out[r.Path] = RouteCanonical
		default:
			out[r.Path] = RouteVacant
		}
	}
	return out, nil
}

// NativeCanonicals is the editor's resource resolver: the path the storefront serves each product,
// collection, page or article at, "" for one that is gone or hidden. Every resource has an answer.
func NativeCanonicals(ctx context.Context, tx pgx.Tx, s RedirectScope, refs []RedirectResource) (map[RedirectResource]string, error) {
	type wanted struct {
		Kind string `json:"kind"`
		ID   int64  `json:"id"`
	}
	ask := make([]wanted, 0, len(refs))
	for _, r := range refs {
		id, ok := positiveID(r.ID)
		if !ok {
			return nil, ErrRedirectInvalid
		}
		ask = append(ask, wanted{r.Kind, id})
	}
	raw, err := json.Marshal(ask)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New(tx).NativeRedirectCanonicals(ctx, raw)
	if err != nil {
		return nil, err
	}
	out := make(map[RedirectResource]string, len(rows))
	for _, r := range rows {
		path := r.Path
		// A slug the redirect path rules do not admit has no address a redirect can name.
		if p, ok := redirectPath(path); !ok || p != path {
			path = ""
		}
		out[RedirectResource{Kind: r.Kind, ID: strconv.FormatInt(r.ID, 10)}] = path
	}
	return out, nil
}
