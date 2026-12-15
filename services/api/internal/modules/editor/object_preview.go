package editor

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"regexp"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ErrObjectNotPreviewable: the entry's definition has online-store pages off.
var ErrObjectNotPreviewable = errors.New("enable online-store pages for this definition before previewing")

var objectIdentity = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

func (s *Service) CreateObjectPreview(ctx context.Context, store, theme uuid.UUID, entryID string) (PreviewSession, error) {
	return s.CreateObjectPreviewKind(ctx, store, theme, entryID, "link")
}
func (s *Service) CreateObjectPreviewKind(ctx context.Context, store, theme uuid.UUID, entryID, kind string) (PreviewSession, error) {
	if kind != "editor" && kind != "link" {
		return PreviewSession{}, ErrNotFound
	}
	if !objectIdentity.MatchString(entryID) {
		return PreviewSession{}, ErrNotFound
	}
	// Check local ownership (the theme row only) before reading merchant
	// content or minting a capability.
	if _, err := sqlc.New(s.deps.DB).GetTheme(ctx, theme); errors.Is(err, pgx.ErrNoRows) {
		return PreviewSession{}, ErrNotFound
	} else if err != nil {
		return PreviewSession{}, err
	}
	return PreviewSession{}, customdata.ErrUnsupported
}
