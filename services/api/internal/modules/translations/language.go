package translations

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"

	"tabcommerce.io/domain/storefront/data"
)

var (
	ErrScopeUnavailable       = errors.New("the requested translation operation is unavailable")
	ErrTitleSourceUnavailable = errors.New("the store's language directory is not ready")
	ErrTitlePageMissing       = errors.New("no published page with this id")
)

func admitTitleLocale(ctx context.Context, q *sqlc.Queries, store uuid.UUID, locale string) error {
	directory, err := q.LockPageTranslationDirectory(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTitleSourceUnavailable
	}
	if err != nil {
		return err
	}
	var applied data.MarketDirectory
	if json.Unmarshal(directory, &applied) != nil || applied.Markets == nil {
		return ErrTitleSourceUnavailable
	}
	for _, market := range applied.Markets {
		for _, path := range market.Paths {
			if path.Locale == locale {
				return nil
			}
		}
	}
	return ErrInvalidField
}
