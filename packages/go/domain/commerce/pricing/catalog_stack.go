package pricing

import (
	"fmt"
	"slices"
)

// CatalogStackMarket describes a resolved parent edge and the market's own
// assignment, never a flattened effective catalog. Nil Direct means the
// authority read succeeded and there is no assignment (including Store default).
type CatalogStackMarket struct {
	ParentID        string
	InheritCatalogs bool
	Direct          *AssignedCatalog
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
	stack := []CatalogCandidate{}
	seen := map[string]bool{}
	for {
		m, ok := markets[marketID]
		if !ok || marketID == "" {
			return nil, fmt.Errorf("unknown catalog market %q", marketID)
		}
		if seen[marketID] {
			return nil, fmt.Errorf("cycle in catalog market lineage at %q", marketID)
		}
		seen[marketID] = true
		if !m.InheritCatalogs && m.Direct != nil {
			c := m.Direct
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
				ID: c.ID, Included: included, Source: c.Source,
				FixedPrice: price.FixedPrice, CompareAtPrice: price.CompareAtPrice, AdjustmentPercent: c.AdjustmentPercent, Tiers: price.Tiers,
			})
		}
		if m.ParentID == "" {
			return stack, nil
		}
		marketID = m.ParentID
	}
}
