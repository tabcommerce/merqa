package pages

import (
	"context"

	"github.com/google/uuid"

	shared "tabcommerce.io/domain/storefront"
)

func (s *Service) RecommendMarket(ctx context.Context, store uuid.UUID, country, path string) (*shared.MarketRecommendation, error) {
	if s.deps.Markets == nil || country == "" {
		return nil, nil
	}
	dir, err := s.deps.Markets(ctx, store)
	if err != nil {
		return nil, err
	}
	_, rest, _ := shared.Resolve(dir, path)
	route, _, ok := ParseRoute(rest, nil)
	if !ok || route.Kind == "checkout" || route.Kind == "account" || route.Kind == "order_pay" || route.Kind == "recovery" || route.Kind == "order_received" || route.Kind == "cart" {
		return nil, nil
	}
	return shared.RecommendMarket(dir, country, path), nil
}
