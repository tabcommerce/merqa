package storefronturls

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ImportAlias records an old public address in the page transaction. The batch owner
// invalidates once on completion. An unchanged canonical address already has coverage.
func ImportAlias(ctx context.Context, tx pgx.Tx, store uuid.UUID, path, kind string, target int64) (bool, error) {
	scope := RedirectScope{StoreID: store}
	scope.resolve()
	ref := RedirectResource{Kind: kind, ID: strconv.FormatInt(target, 10)}
	paths, err := NativeCanonicals(ctx, tx, scope, []RedirectResource{ref})
	if err != nil {
		return false, err
	}
	canonical := paths[ref]
	if canonical == "" {
		return false, nil
	}
	if canonical == path {
		return true, nil
	}
	q := sqlc.New(tx)
	state, err := lockRedirects(ctx, q, scope)
	if err != nil {
		return false, err
	}
	// WordPress language negotiation appends lang to a real permalink. Native
	// redirects match the path and preserve the incoming query. Query-selected
	// objects (such as /?p=42) cannot be represented by a path redirect.
	if u, err := url.ParseRequestURI(path); err == nil && u.RawQuery != "" {
		values, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(values) != 1 || len(values["lang"]) != 1 || values.Get("lang") == "" || u.Path == "/" {
			return false, nil
		}
		path = u.EscapedPath()
		if path == canonical {
			return true, nil
		}
	}
	from, ok := redirectPath(path)
	if !ok {
		return false, nil
	}
	old, err := q.RedirectCandidates(ctx, sqlc.RedirectCandidatesParams{SourceID: scope.SourceID, Paths: []string{from}})
	if err != nil {
		return false, err
	}
	for _, r := range old {
		if r.Source == from {
			return r.Kind == kind && r.ResourceID == ref.ID || r.Target == canonical, nil
		}
	}
	editor := RedirectEditor{Routes: NativeRoutes, Canonicals: NativeCanonicals}
	_, last, err := editor.apply(ctx, tx, scope, "record_alias", Mutation{Source: path}, state.LastID, &ref, false)
	if err != nil {
		return false, err
	}
	return true, q.RedirectSetState(ctx, sqlc.RedirectSetStateParams{SourceID: scope.SourceID, Revision: state.Revision + 1, LastID: last})
}

// ImportRedirect applies the native editor's occupancy, chain and target checks inside
// the checkpoint transaction. Source-site absolute destinations become local paths.
func ImportRedirect(ctx context.Context, tx pgx.Tx, store uuid.UUID, target int64, sourceURL, from, to string) (int64, error) {
	scope := RedirectScope{StoreID: store}
	scope.resolve()
	if base, err := url.Parse(sourceURL); err == nil {
		if u, err := url.Parse(to); err == nil && u.IsAbs() && u.User == nil && strings.EqualFold(u.Host, base.Host) && (u.Scheme == "http" || u.Scheme == "https") {
			to = u.RequestURI()
		}
	}
	q := sqlc.New(tx)
	state, err := lockRedirects(ctx, q, scope)
	if err != nil {
		return 0, err
	}
	// A source plugin may point to a permalink that the catalog stage just moved.
	if path, _, ok := strings.Cut(to, "?"); strings.HasPrefix(path, "/") && !ok {
		path, valid := redirectPath(path)
		if !valid {
			return 0, ErrRedirectInvalid
		}
		candidates, err := q.RedirectCandidates(ctx, sqlc.RedirectCandidatesParams{SourceID: scope.SourceID, Paths: []string{path}})
		if err != nil {
			return 0, err
		}
		for _, r := range candidates {
			if r.Source != path || r.Kind == "manual" {
				continue
			}
			ref := RedirectResource{Kind: r.Kind, ID: r.ResourceID}
			canonical, err := NativeCanonicals(ctx, tx, scope, []RedirectResource{ref})
			if err != nil {
				return 0, err
			}
			if canonical[ref] != "" {
				to = canonical[ref]
			}
		}
	}
	m := Mutation{Source: from, Target: to}
	action := "redirect"
	if target != 0 {
		action = "update"
		m.ID = strconv.FormatInt(target, 10)
	}
	editor := RedirectEditor{Routes: NativeRoutes, Canonicals: NativeCanonicals}
	_, last, err := editor.apply(ctx, tx, scope, action, m, state.LastID, nil, false)
	if err != nil {
		return 0, err
	}
	if target == 0 {
		target = last
	}
	return target, q.RedirectSetState(ctx, sqlc.RedirectSetStateParams{SourceID: scope.SourceID, Revision: state.Revision + 1, LastID: last})
}
