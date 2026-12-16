package catalogstock

import (
	"slices"

	"tabcommerce.io/domain/commerce/pricing"
)

// ListsAny checks a product's published variants against another storefront
// in the same catalog snapshot. A simple product has one concrete id of zero.
func (m Market) ListsAny(market string, product int64, variants []int64) (bool, error) {
	for _, variant := range variants {
		stack, err := pricing.ResolveCatalogStack(m.stack, market, product, variant)
		if err != nil {
			return false, err
		}
		if len(stack) == 0 || slices.ContainsFunc(stack, func(c pricing.CatalogCandidate) bool { return c.Included }) {
			return true, nil
		}
	}
	return false, nil
}

// ListingFilter describes the union of the market's catalogs before SQL
// pagination. Open means Products is a deny list, otherwise it is an allow
// list. Variant ids are globally unique within the store.
type ListingFilter struct {
	Open                       bool
	Products, ExcludedVariants []int64
}

func (m Market) ListingFilter() (ListingFilter, error) {
	out := ListingFilter{Open: true, Products: []int64{}, ExcludedVariants: []int64{}}
	if m.stack == nil {
		return out, nil
	}
	// Count how many catalogs admit each exceptional parent, relative to
	// the default number of "all" catalogs. A variant is blocked only if
	// every catalog admitting its parent explicitly excludes that variant.
	defaults := 0
	delta := map[int64]int{}
	type variation struct{ product, id int64 }
	blocked := map[variation]int{}
	id := m.ID
	catalogs := 0
	for depth := 0; id != ""; depth++ {
		node, ok := m.stack[id]
		if !ok || depth >= len(m.stack) {
			return ListingFilter{}, ErrUnavailable
		}
		id = node.ParentID
		c := node.Direct
		if node.InheritCatalogs || c == nil {
			continue
		}
		catalogs++
		all := c.Selection == "all"
		if all {
			defaults++
		} else if c.Selection != "selected" {
			return ListingFilter{}, ErrUnavailable
		}
		selected := map[int64]bool{}
		for _, p := range c.ProductIDs {
			if selected[p] {
				continue
			}
			selected[p] = true
			if all {
				delta[p]--
			} else {
				delta[p]++
			}
		}
		for p, ids := range c.ExcludedVariants {
			if selected[p] == all {
				continue
			}
			seen := map[int64]bool{}
			for _, v := range ids {
				if !seen[v] {
					blocked[variation{p, v}]++
					seen[v] = true
				}
			}
		}
	}
	if catalogs == 0 {
		return out, nil
	}
	out.Open = defaults > 0
	for p, n := range delta {
		if (defaults+n > 0) != out.Open {
			out.Products = append(out.Products, p)
		}
	}
	for v, n := range blocked {
		if defaults+delta[v.product] == n {
			out.ExcludedVariants = append(out.ExcludedVariants, v.id)
		}
	}
	return out, nil
}
