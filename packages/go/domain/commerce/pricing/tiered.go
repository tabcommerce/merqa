package pricing

func (s *actionState) tiered(a CartAction, eligible []int64, e *actionEffect) error {
	var last int64
	unit := int64(-1)
	qty := discountSum(eligible)
	if len(a.Steps) == 0 {
		return ErrDefinition
	}
	for _, step := range a.Steps {
		if step.Minimum <= last || step.Amount < 0 || step.Amount > maxPromotionMinor {
			return ErrDefinition
		}
		last = step.Minimum
		if qty >= step.Minimum {
			unit = step.Amount
		}
	}
	if unit >= 0 {
		e.take = eligible
		bases := s.values(e.take)
		for i, v := range bases {
			e.cuts[i] = max(0, v-unit*e.take[i])
		}
	}
	return nil
}
