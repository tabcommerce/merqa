package customdata

import (
	"context"
	"github.com/google/uuid"
	"time"
)

type PreviewResult struct {
	ID         uuid.UUID `json:"id"`
	ThemeID    uuid.UUID `json:"theme_id"`
	Kind       string    `json:"kind" enum:"editor,link"`
	Origin     string    `json:"origin"`
	Sequence   int64     `json:"sequence"`
	RevisionID string    `json:"revision_id,omitempty"`
	URL        string    `json:"url"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func (s *Service) Preview(ctx context.Context, store, theme uuid.UUID, id, kind string) (PreviewResult, error) {
	return PreviewResult{}, ErrUnsupported
}
