package themes

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// NeedsPreviewSandbox compares the immutable revision pinned by the preview
// session with the live theme. Only the preview needs this decision.
func (s *Service) NeedsPreviewSandbox(ctx context.Context, store, revision uuid.UUID) (bool, error) {
	isolated := true
	err := s.readTx(ctx, store, func(q *sqlc.Queries) error {
		main, err := q.CurrentMainRevision(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if main.ID == revision {
			isolated = false
			return nil
		}
		live, err := q.ThemeRevisionManifest(ctx, main.ID)
		if err != nil {
			return err
		}
		draft, err := q.ThemeRevisionManifest(ctx, revision)
		if err != nil {
			return err
		}
		if len(draft) == 0 {
			return ErrRevisionIncomplete
		}
		hashes := make(map[string][]byte, len(live))
		for _, file := range live {
			hashes[file.Path] = file.Sha256
		}
		for _, file := range draft {
			if strings.HasPrefix(file.Path, "assets/") && strings.HasSuffix(strings.ToLower(file.Path), ".js") && !bytes.Equal(hashes[file.Path], file.Sha256) {
				return nil
			}
		}
		isolated = false
		return nil
	})
	return isolated, err
}
