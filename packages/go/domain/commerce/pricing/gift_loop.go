package pricing

func (s *actionState) giftLoop(a CartAction, eligible []int64, e *actionEffect) error {
	if a.GiftVariant < 1 || a.Buy < 1 || a.Get < 1 || a.Get > 1_000_000 || a.MaxUses < 0 {
		return ErrDefinition
	}
	uses := discountSum(eligible) / a.Buy
	if a.MaxUses > 0 {
		uses = min(uses, a.MaxUses)
	}
	e.gift = uses * a.Get
	return nil
}
