package customerevents

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/merchantfeed"
)

var ErrContainer = errors.New("enter a valid web container ID")

// Tag is the store's Google Tag Manager web container ID, or "" when none is set.
func (s *Service) Tag(ctx context.Context, store uuid.UUID) (string, error) {
	return sqlc.New(s.deps.DB).GetGoogleTagContainer(ctx)
}

// SaveTag sets the container (an empty ID clears it); a change invalidates the store's cached pages.
func (s *Service) SaveTag(ctx context.Context, store uuid.UUID, raw string) (string, error) {
	id := strings.ToUpper(strings.TrimSpace(raw))
	if id != "" && !merchantfeed.ValidContainer(id) {
		return "", ErrContainer
	}
	return id, sqlc.New(s.deps.DB).SaveGoogleTagContainer(ctx, id)
}
