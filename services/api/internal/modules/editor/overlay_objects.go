package editor

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/themeproto"
)

func (s *Service) updateObjectOverlay(ctx context.Context, store, session uuid.UUID, seq int64, overlay []byte) (int64, error) {
	q := sqlc.New(s.deps.DB)
	args := sqlc.UpdatePreviewObjectOverlayParams{SessionID: session, Sequence: seq}
	// UpdatePreviewObjectOverlay rechecks expiry and sequence after staging.
	if len(overlay) != 0 {
		ref, lease, err := themes.StageObject(ctx, s.deps.DB, store, s.deps.OverlayObjects, assetstore.NewThemeObjectRef(assetstore.ThemeFile, overlay), overlay)
		if err != nil {
			return 0, err
		}
		args.ObjectID = pgtype.UUID{Bytes: ref.Generation, Valid: true}
		args.LeaseEnd = lease
	}
	applied, err := q.UpdatePreviewObjectOverlay(ctx, args)
	if !errors.Is(err, pgx.ErrNoRows) {
		return applied, err
	}
	if current, err := checkOverlayTarget(ctx, q, session, seq); err != nil {
		return current.Sequence, err
	}
	return 0, themes.ErrContentReservation
}

func checkOverlayTarget(ctx context.Context, q *sqlc.Queries, session uuid.UUID, seq int64) (sqlc.PreviewSession, error) {
	current, err := q.GetPreviewSession(ctx, session)
	if errors.Is(err, pgx.ErrNoRows) {
		return sqlc.PreviewSession{}, ErrNotFound
	}
	if err != nil {
		return sqlc.PreviewSession{}, err
	}
	if current.Kind != "editor" {
		return sqlc.PreviewSession{}, &OverlayError{Issues: []themeproto.Issue{{Message: "preview links render the saved theme and take no unsaved documents"}}}
	}
	if current.Sequence >= seq {
		return current, ErrStaleSequence
	}
	return current, nil
}
