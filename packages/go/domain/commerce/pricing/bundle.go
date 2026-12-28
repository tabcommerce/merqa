package pricing

import "cmp"

// Bundle parts identify a specific sellable item. Simple products have no variant.
func (l DiscountLine) bundleID() int64 {
	return cmp.Or(l.Variant, l.ProductID)
}

func (s *actionState) bundle(a CartAction, eligible []int64, e *actionEffect) error {
	if len(a.Components) == 0 || a.AmountMinor < 0 || a.AmountMinor > maxPromotionMinor {
		return ErrDefinition
	}
	seen := map[int64]bool{}
	sets := int64(1_000_000_000)
	for _, c := range a.Components {
		if c.Quantity < 1 || c.Variant < 1 || seen[c.Variant] {
			return ErrDefinition
		}
		seen[c.Variant] = true
		var count int64
		for i, n := range eligible {
			if s.Cart.Lines[i].bundleID() == c.Variant {
				count += n
			}
		}
		sets = min(sets, count/c.Quantity)
	}
	for _, c := range a.Components {
		need := sets * c.Quantity
		for i, n := range eligible {
			if s.Cart.Lines[i].bundleID() == c.Variant {
				e.take[i] = min(n, need)
				need -= e.take[i]
			}
		}
	}
	bases := s.values(e.take)
	e.cuts = allocate(max(0, discountSum(bases)-sets*a.AmountMinor), bases)
	return nil
}
