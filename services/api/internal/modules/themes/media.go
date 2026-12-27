package themes

import (
	"context"
	"crypto/sha256"
	"strings"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// ResolvePendingImages fills missing references after a manifest copy,
// restore or upgrade. Fetch protected object generations outside transactions.
// The database verifies the document digest against the still-current manifest.
func (s *Service) ResolvePendingImages(ctx context.Context) error {
	q := sqlc.New(s.deps.DB)
	for {
		rows, err := q.PendingThemeMedia(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		if s.deps.ContentObjects == nil {
			return ErrRevisionIncomplete
		}
		needs := contentNeeds{}
		for _, r := range rows {
			needs.add(r.Sha256, int64(r.Size))
		}
		refs, err := resolveThemeContent(ctx, q, needs, true)
		if err != nil {
			return err
		}
		docs, err := s.readThemeContent(ctx, refs)
		if err != nil {
			return err
		}
		bodies := make([][]byte, 0, len(docs))
		for _, body := range docs {
			bodies = append(bodies, body)
		}
		if err = q.ResolveThemeMedia(ctx, bodies); err != nil {
			return err
		}
		// Never spin on an invalid document. A concurrent change can leave a
		// new pending row, and the next attempt will verify its new generation.
		if len(rows) < 16 {
			return nil
		}
		next, err := q.PendingThemeMedia(ctx)
		if err != nil || len(next) == 0 {
			return err
		}
		for _, r := range next {
			if _, exists := needs[[sha256.Size]byte(r.Sha256)]; exists {
				return ErrRevisionIncomplete
			}
		}
	}
}

func indexThemeDocuments(ctx context.Context, q *sqlc.Queries, docs map[string][]byte) error {
	var bodies [][]byte
	for path, body := range docs {
		if path == "config/settings_data.json" || (strings.HasPrefix(path, "sections/") || strings.HasPrefix(path, "templates/")) && strings.HasSuffix(path, ".json") {
			bodies = append(bodies, body)
		}
	}
	if len(bodies) == 0 {
		return nil
	}
	return q.ResolveThemeMedia(ctx, bodies)
}
