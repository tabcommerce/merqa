package catalog

import (
	"context"
	"net/http"

	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
)

// Observe takes a discovery event (a search, a listing view). The store keeps
// no discovery statistics of its own, so a valid event is accepted and not
// counted; an unknown host or market is still refused.
func (s *Service) Observe(ctx context.Context, host, market, locale string, _ *http.Request, _ bool, _ storeapi.DiscoveryEvent) (storeapi.DiscoveryResult, error) {
	if s.deps.PublicHost == nil {
		return storeapi.DiscoveryResult{}, sites.ErrUnknownHost
	}
	_, _, err := s.selection(ctx, s.deps.PublicHost, host, market, locale)
	return storeapi.DiscoveryResult{}, err
}
