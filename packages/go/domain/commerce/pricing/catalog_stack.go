package pricing

import (
	"fmt"
	"slices"
)

// CatalogStackMarket keeps the market's own assignment separate from the
// buyer's location. A nil Direct means no explicit catalog for this market.
type CatalogStackMarket struct {
	ParentID        string
	InheritCatalogs bool
	Direct          *AssignedCatalog
	Location        []*AssignedCatalog // authorized buyer's assignments, oldest first
}

// AssignedCatalog carries the catalog's currency/precision and its assigning
// market's effective rate in Source. Prices are keyed by concrete Woo ID.
type AssignedCatalog struct {
	ID, AdjustmentPercent, Selection string
	Source                           CatalogMarket
	ProductIDs                       []int64           // included parents for selected, excluded parents for all
	ExcludedVariants                 map[int64][]int64 // parent product ID -> concrete variation IDs
	Prices                           map[int64]CatalogItemPrice
}

type CatalogItemPrice struct {
	CompareAtPrice string        `json:"compare_at_price"`
	FixedPrice     string        `json:"price"`
	Tiers          []CatalogTier `json:"tiers"`
}

// CatalogAssignments returns the location's catalogs followed by explicit
// market assignments, nearest first. Location assignments are specific to
// this storefront and never inherited by another storefront.
func CatalogAssignments(markets map[string]CatalogStackMarket, marketID string) ([]*AssignedCatalog, error) {
	out := slices.Clip(markets[marketID].Location)
	for depth := 0; ; depth++ {
		m, ok := markets[marketID]
		if !ok || marketID == "" {
			return nil, fmt.Errorf("unknown catalog market %q", marketID)
		}
		if depth >= len(markets) {
			return nil, fmt.Errorf("cycle in catalog market lineage at %q", marketID)
		}
		if !m.InheritCatalogs && m.Direct != nil {
			out = append(out, m.Direct)
		}
		if m.ParentID == "" {
			return out, nil
		}
		marketID = m.ParentID
	}
}

// ResolveCatalogStack projects policy from one store and origin for a product
// (variantID zero) or one of its concrete variants. Call only after a successful
// authority read. A known unrestricted market yields a non-nil empty stack;
// an unresolved lineage yields nil, never a partial stack for ResolveCatalogOffer.
func ResolveCatalogStack(markets map[string]CatalogStackMarket, marketID string, productID, variantID int64) ([]CatalogCandidate, error) {
	if productID < 1 || variantID < 0 {
		return nil, fmt.Errorf("invalid catalog product or variant identity")
	}
	concreteID := productID
	if variantID != 0 {
		concreteID = variantID
	}
	assignments, err := CatalogAssignments(markets, marketID)
	if err != nil {
		return nil, err
	}
	locationCount := len(markets[marketID].Location)
	stack := make([]CatalogCandidate, 0, len(assignments))
	for i, c := range assignments {
		included := slices.Contains(c.ProductIDs, productID)
		switch c.Selection {
		case "selected":
		case "all":
			included = !included
		default:
			return nil, fmt.Errorf("unknown selection for catalog %q", c.ID)
		}
		if variantID != 0 {
			included = included && !slices.Contains(c.ExcludedVariants[productID], variantID)
		}
		price := c.Prices[concreteID]
		stack = append(stack, CatalogCandidate{
			ID: c.ID, Location: i < locationCount, Included: included, Source: c.Source,
			FixedPrice: price.FixedPrice, CompareAtPrice: price.CompareAtPrice, AdjustmentPercent: c.AdjustmentPercent, Tiers: price.Tiers,
		})
	}
	return stack, nil
}
