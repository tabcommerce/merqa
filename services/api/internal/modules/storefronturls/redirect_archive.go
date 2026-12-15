package storefronturls

import (
	"context"
	"errors"
	"io"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type RedirectArchiveScope struct {
	SourceID uuid.UUID `json:"source_id"`
	Revision int64     `json:"revision"`
	LastID   int64     `json:"last_id"`
}

// Export all sources, including retired ones, in the archive writer's consistent snapshot.
func ExportRedirectScopes(ctx context.Context, db sqlc.DBTX, store, after uuid.UUID) ([]RedirectArchiveScope, error) {
	rows, err := sqlc.New(db).RedirectExportScopes(ctx, after)
	if err != nil {
		return nil, err
	}
	out := make([]RedirectArchiveScope, len(rows))
	for i, r := range rows {
		out[i] = RedirectArchiveScope(r)
	}
	return out, nil
}

func ExportRedirectRows(ctx context.Context, db sqlc.DBTX, s RedirectScope, after int64) ([]Redirect, error) {
	rows, err := sqlc.New(db).RedirectPage(ctx, sqlc.RedirectPageParams{SourceID: s.SourceID, AfterID: after, PageSize: 250})
	if err != nil {
		return nil, err
	}
	out := make([]Redirect, len(rows))
	for i, r := range rows {
		out[i] = Redirect(r)
	}
	return out, nil
}

// RestoreRedirects reads validated local bundle input (up to 250 rows at a time,
// io.EOF after the final batch), never a network stream while holding tx.
// The caller must roll back on error. Recovery restores stored intent, not a
// claim that an old path remains available in today's public catalog.
func RestoreRedirects(ctx context.Context, tx pgx.Tx, store uuid.UUID, h RedirectArchiveScope, next func() ([]Redirect, error)) error {
	s := RedirectScope{store, h.SourceID}
	if !s.valid() || h.LastID < 0 || h.Revision < 1 {
		return ErrRedirectInvalid
	}
	q := sqlc.New(tx)
	inserted, err := q.RedirectInit(ctx, s.SourceID)
	if err != nil {
		return err
	}
	if inserted == 0 {
		return ErrRedirectOccupied
	}
	var after int64
	for {
		rows, err := next()
		if errors.Is(err, io.EOF) && len(rows) == 0 {
			break
		}
		if err != nil {
			return err
		}
		if len(rows) == 0 || len(rows) > 250 {
			return ErrRedirectInvalid
		}
		for _, r := range rows {
			id, ok := positiveID(r.ID)
			path, pathOK := redirectPath(r.Source)
			if !ok || id <= after || id > h.LastID || !pathOK || path != r.Source || path == "/" || path == "/collections/all" {
				return ErrRedirectInvalid
			}
			after = id
			if r.Kind == "manual" {
				target, _, ok := redirectTarget(r.Target)
				if !ok || target != r.Target || r.ResourceID != "0" {
					return ErrRedirectInvalid
				}
			} else if r.Target != "" || !(RedirectResource{r.Kind, r.ResourceID}).valid() {
				return ErrRedirectInvalid
			}
		}
		if err := putRedirectRows(ctx, q, s, rows); err != nil {
			return err
		}
	}
	chain, err := q.RedirectHasStoredChain(ctx, s.SourceID)
	if err != nil {
		return err
	}
	if chain {
		return ErrRedirectChain
	}
	return q.RedirectSetState(ctx, sqlc.RedirectSetStateParams{SourceID: s.SourceID, Revision: h.Revision, LastID: h.LastID})
}
