package pricing

import "slices"

func (s *actionState) spendGet(a CartAction, eligible []int64, e *actionEffect) error {
	if a.Threshold <= 0 || (a.Basis != "before" && a.Basis != "after") || a.AmountMinor < 0 || (a.AmountMinor == 0) == (a.GiftVariant == 0) {
		return ErrDefinition
	}
	if a.GiftVariant != 0 && (a.Get <= 0 || a.Get > 1_000_000 || a.GiftVariant < 1) {
		return ErrDefinition
	}
	bases := slices.Clone(s.balance)
	var subtotal int64
	for i, v := range bases {
		l := s.Cart.Lines[i]
		if len(a.Variants) > 0 && !slices.Contains(a.Variants, l.Variant) {
			bases[i] = 0
			continue
		}
		if a.Basis == "before" {
			v = l.BaseMinor
		}
		subtotal += v
	}
	if subtotal >= a.Threshold {
		if a.GiftVariant > 0 {
			e.gift = a.Get
		} else {
			e.cuts = allocate(a.AmountMinor, bases)
		}
	}
	return nil
}
