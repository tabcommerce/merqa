package themes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
)

var ErrSnapshotNotFound = errors.New("theme snapshot not found")

// SnapshotImage is a private desktop screenshot for one store theme.
type SnapshotImage struct {
	Body        []byte
	ContentType string
	ETag        string
}

// snapshotMeta adds a theme's preview to it. Nothing works off the queue of a deployment that captures no
// previews, so what is not ready there is unavailable, not pending.
func (s *Service) snapshotMeta(t Theme, hasObject bool, state string, capturedVersion int64) Theme {
	if !s.deps.SnapshotsEnabled && state != "ready" {
		state = "unavailable"
	}
	t.SnapshotState = state
	t.SnapshotVersion = capturedVersion
	t.HasSnapshot = hasObject
	return t
}

// ReadSnapshot loads the private desktop snapshot for a theme owned by storeID.
func (s *Service) ReadSnapshot(ctx context.Context, storeID, themeID uuid.UUID) (SnapshotImage, error) {
	if s.deps.SnapshotObjects == nil {
		return SnapshotImage{}, ErrSnapshotNotFound
	}
	row, err := sqlc.New(s.deps.DB).GetThemeSnapshot(ctx, themeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SnapshotImage{}, ErrSnapshotNotFound
	}
	if err != nil {
		return SnapshotImage{}, err
	}
	if !row.ObjectID.Valid || len(row.Sha256) != sha256.Size || !row.Size.Valid || row.ContentType == "" {
		return SnapshotImage{}, ErrSnapshotNotFound
	}
	ref := assetstore.ThemeObjectRef{
		Kind:       assetstore.ThemeSnapshot,
		Hash:       [sha256.Size]byte(row.Sha256),
		Size:       row.Size.Int64,
		Generation: uuid.UUID(row.ObjectID.Bytes),
	}
	body, err := s.deps.SnapshotObjects.Read(ctx, ref)
	if errors.Is(err, assetstore.ErrObjectMissing) {
		return SnapshotImage{}, ErrSnapshotNotFound
	}
	if err != nil {
		return SnapshotImage{}, err
	}
	return SnapshotImage{
		Body:        body,
		ContentType: row.ContentType,
		ETag:        `"` + hex.EncodeToString(row.Sha256) + `"`,
	}, nil
}
