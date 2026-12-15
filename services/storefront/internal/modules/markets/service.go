// Package markets knows each store's markets (market-inheritance.md "Directory"):
// which market and language a URL prefix selects. The directory is derived
// from the store's own markets document in PostgreSQL.
package markets

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	shared "tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
)

type Deps struct {
	Domains func(context.Context, uuid.UUID) ([]string, error)
	// Read is the stored directory (sites.Service.MarketDirectory): a primary-key read on every request,
	// answered from the last read for up to a minute while PostgreSQL cannot be reached (package lastgood),
	// or the region's published manifest.
	Read func(context.Context, uuid.UUID) (*data.MarketDirectory, error)
}

type Service struct{ deps Deps }

func New(deps Deps) *Service { return &Service{deps: deps} }

// Directory is the store's market directory with its verified market domains.
// A store without markets serves its default market without prefixes.
func (s *Service) Directory(ctx context.Context, storeID uuid.UUID) (*data.MarketDirectory, error) {
	dir, err := s.deps.Read(ctx, storeID)
	if err != nil {
		return nil, fmt.Errorf("markets: %w", err)
	}
	hosts := []string{}
	if s.deps.Domains != nil {
		hosts, err = s.deps.Domains(ctx, storeID)
		if err != nil {
			return nil, err
		}
	}
	return shared.WithVerifiedMarketDomains(dir, hosts), nil
}

type Selection = shared.Selection

var Resolve = shared.Resolve
var Find = shared.Find
var PrimaryOnly = shared.PrimaryOnly
