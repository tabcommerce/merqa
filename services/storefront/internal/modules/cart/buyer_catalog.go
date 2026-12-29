package cart

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/commerce/business"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// BuyerCatalog authenticates before opening the catalog transaction. Only
// the buyer ID and cart digest are needed inside the catalog snapshot.
func (s *Service) BuyerCatalog(ctx context.Context, store uuid.UUID, token, session string) (commerceread.BuyerCatalog, error) {
	if s == nil || s.deps.Customer == nil || session == "" || !tokenShape.MatchString(token) {
		return nil, nil
	}
	if _, preview := sites.CurrentPreview(ctx); preview {
		return nil, nil
	}
	customer, err := s.deps.Customer(ctx, store, session)
	if errors.Is(err, ErrSignedOut) {
		return nil, nil
	}
	if err != nil || customer.ID <= 0 {
		return nil, err
	}
	id, hash := customer.ID, sessionHash(token)
	return func(ctx context.Context, q *sqlc.Queries, source uuid.UUID) ([]string, error) {
		if source != store {
			return nil, nil
		}
		row, err := q.ReadCart(ctx, sqlc.ReadCartParams{SourceID: store, SessionHash: hash})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var selected selection
		if !row.QuoteExpires.After(s.now()) || json.Unmarshal(row.Selection, &selected) != nil || selected.Buyer != id || selected.LocationID == "" {
			return nil, nil
		}
		buyer := strconv.FormatInt(id, 10)
		locations, err := q.BuyerLocations(ctx, buyer)
		if err != nil {
			return nil, err
		}
		for _, location := range locations {
			if strconv.FormatInt(location.ID, 10) != selected.LocationID {
				continue
			}
			var policy business.CompanyPurchasing
			if json.Unmarshal(location.Purchasing, &policy) == nil && (policy.Buyers[buyer] == "ordering" || policy.Buyers[buyer] == "admin") {
				return policy.AssignedCatalogs(), nil
			}
		}
		return nil, nil
	}, nil
}
