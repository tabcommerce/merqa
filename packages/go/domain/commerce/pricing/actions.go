package pricing

import (
	"cmp"
	"maps"
	"math"
	"slices"
)

type BundleComponent struct {
	Variant  int64 `json:"variant"`
	Quantity int64 `json:"quantity"`
}

// CartAction carries the parameters of an already qualified and selected rule.
type CartAction struct {
	ID, CapMinor                                                        int64
	Priority, Revision                                                  int32
	Kind, Basis                                                         string
	Variants                                                            []int64
	Components                                                          []BundleComponent
	Steps                                                               []PromotionStep
	Zones, Methods                                                      []string
	AmountMinor, Threshold, Buy, Get, MaxUses, GiftVariant, BasisPoints int64
}

// ActionFacts are resolved by the caller on the same snapshot as the paid cart.
// Gifts carries sellable surplus after reserving the paid quantities.
type ActionFacts struct {
	Zone, Method string
	Gifts        map[int64]PromotionGiftStock
	// GiftOwners groups variants drawing on the same sellable surplus.
	GiftOwners map[int64]int64
}

type ActionQuote struct {
	Cart        DiscountSnapshot
	Allocations []DiscountAllocation
	Shortfalls  map[int64]int64
	// Occupied counts qualifying and reward units on each original paid line, by rule.
	Occupied map[int64][]int64
	// GiftLines maps issuing rule ID to its index in Cart.Lines, including gifts priced at zero.
	GiftLines map[int64]int
}

type actionState struct {
	ActionQuote
	issuedByOwner             map[int64]int64
	facts                     ActionFacts
	units, available, balance []int64 // paid units, their unoccupied value, and total remaining line value
	shipping, total           int64
}

// QuoteCartActions evaluates selected actions on a paid cart and returns the
// expanded snapshot and allocations indexed against that same snapshot.
func QuoteCartActions(cart DiscountSnapshot, facts ActionFacts, rules []CartAction) (ActionQuote, error) {
	if !promotionCurrency.MatchString(cart.Currency) || cart.ShippingMinor < 0 {
		return ActionQuote{}, ErrPromotionFacts
	}
	cart.Lines = slices.Clone(cart.Lines)
	facts.Gifts = maps.Clone(facts.Gifts)
	s := actionState{ActionQuote: ActionQuote{Cart: cart, Shortfalls: make(map[int64]int64), Occupied: make(map[int64][]int64), GiftLines: make(map[int64]int)}, facts: facts, issuedByOwner: make(map[int64]int64), shipping: cart.ShippingMinor}
	extended := slices.ContainsFunc(rules, func(a CartAction) bool { return !basicAction(a.Kind) })
	if extended && len(cart.Lines) > 1000 {
		return ActionQuote{}, ErrPromotionFacts
	}
	for _, l := range cart.Lines {
		if l.Quantity <= 0 || l.BaseMinor < 0 || l.BaseMinor > math.MaxInt64-cart.ShippingMinor-s.total || l.Variant < 0 {
			return ActionQuote{}, ErrPromotionFacts
		}
		if extended && (l.Quantity > 1_000_000 || l.BaseMinor > maxPromotionMinor-s.total) {
			return ActionQuote{}, ErrPromotionFacts
		}
		s.total += l.BaseMinor
		s.units = append(s.units, l.Quantity)
		s.available = append(s.available, l.BaseMinor)
	}
	s.balance = slices.Clone(s.available)
	rules = slices.Clone(rules)
	slices.SortFunc(rules, func(a, b CartAction) int { return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.ID, b.ID)) })
	seen := map[int64]bool{}
	for _, a := range rules {
		if a.ID <= 0 || a.CapMinor < 0 || seen[a.ID] {
			return ActionQuote{}, ErrDefinition
		}
		seen[a.ID] = true
		if err := s.apply(a); err != nil {
			return ActionQuote{}, err
		}
	}
	for i := range s.Allocations {
		s.Allocations[i].LineMinor = append(s.Allocations[i].LineMinor, make([]int64, len(s.Cart.Lines)-len(s.Allocations[i].LineMinor))...)
	}
	return s.ActionQuote, nil
}

// Products and variants use one catalog ID sequence. A parent selection
// includes all its variants, while a variant selection stays specific.
func (a CartAction) counts(line DiscountLine) bool {
	return len(a.Variants) == 0 || slices.Contains(a.Variants, line.ProductID) || slices.Contains(a.Variants, line.Variant)
}

func (s *actionState) apply(a CartAction) error {
	eligible := slices.Clone(s.units)
	for i := range eligible {
		if !a.counts(s.Cart.Lines[i]) {
			eligible[i] = 0
		}
	}
	effect := actionEffect{take: make([]int64, len(eligible)), cuts: make([]int64, len(s.Cart.Lines))}
	var err error
	switch a.Kind {
	case "fixed", "percent", "free_shipping", "fixed_per_item":
		err = a.basicOffer(s, &effect)
	case "bundle":
		err = s.bundle(a, eligible, &effect)
	case "tiered":
		err = s.tiered(a, eligible, &effect)
	case "buy_get":
		err = s.buyGet(a, eligible, &effect)
	case "spend_get":
		err = s.spendGet(a, eligible, &effect)
	case "gift_loop":
		err = s.giftLoop(a, eligible, &effect)
	case "shipping_offer":
		err = s.shippingOffer(a, eligible, &effect)
	default:
		return ErrDefinition
	}
	if err != nil {
		return err
	}
	take, cuts, gift, shipping := effect.take, effect.cuts, effect.gift, effect.shipping
	if gift > 0 {
		stock, ok := s.facts.Gifts[a.GiftVariant]
		if !ok || stock.Available < 0 || stock.UnitMinor < 0 || stock.UnitMinor > maxPromotionMinor {
			return ErrPromotionFacts
		}
		if a.CapMinor > 0 && stock.UnitMinor > 0 {
			gift = min(gift, a.CapMinor/stock.UnitMinor)
		}
		owner := s.facts.GiftOwners[a.GiftVariant]
		n := min(gift, max(0, stock.Available-s.issuedByOwner[owner]))
		if n < gift {
			s.Shortfalls[a.ID] = gift - n
		}
		if n == 0 {
			return nil
		}
		if n > 1_000_000 || stock.UnitMinor > (maxPromotionMinor-s.total)/n {
			return ErrPromotionFacts
		}
		value := stock.UnitMinor * n
		if a.Kind == "gift_loop" {
			claimUnits(take, eligible, (1+(n-1)/a.Get)*a.Buy)
		}
		if owner != 0 {
			s.issuedByOwner[owner] += n
		} else {
			stock.Available -= n
			s.facts.Gifts[a.GiftVariant] = stock
		}
		s.GiftLines[a.ID] = len(s.Cart.Lines)
		s.Cart.Lines = append(s.Cart.Lines, DiscountLine{Variant: a.GiftVariant, Quantity: n, BaseMinor: value})
		s.total += value
		cuts = append(cuts, value)
	}
	if gift == 0 && a.CapMinor > 0 && !basicAction(a.Kind) {
		cuts = allocate(a.CapMinor, cuts)
		shipping = min(shipping, a.CapMinor)
	}
	if discountSum(cuts) == 0 && shipping == 0 && gift == 0 {
		return nil
	}
	for len(cuts) < len(s.Cart.Lines) {
		cuts = append(cuts, 0)
	}
	used := s.values(take)
	for i, n := range take {
		if (a.Kind == "spend_get" || basicAction(a.Kind)) && s.balance[i] > 0 {
			part, _ := scaled(cuts[i], s.available[i], s.balance[i])
			s.available[i] -= part
		} else {
			s.available[i] -= used[i]
		}
		s.units[i] -= n
		s.balance[i] -= cuts[i]
	}
	if slices.ContainsFunc(take, func(n int64) bool { return n > 0 }) {
		s.Occupied[a.ID] = take
	}
	s.shipping -= shipping
	s.Allocations = append(s.Allocations, DiscountAllocation{RuleID: a.ID, Revision: a.Revision, LineMinor: cuts, ShippingMinor: shipping})
	return nil
}

type actionEffect struct {
	take, cuts     []int64
	gift, shipping int64
}

func (a CartAction) basicOffer(s *actionState, effect *actionEffect) error {
	cap := a.CapMinor
	if cap == 0 {
		cap = math.MaxInt64
	}
	switch a.Kind {
	case "free_shipping":
		effect.shipping = min(s.shipping, cap)
	case "fixed":
		if a.AmountMinor <= 0 {
			return ErrDefinition
		}
		effect.cuts = allocate(min(a.AmountMinor, cap), s.balance)
	case "percent":
		if a.BasisPoints < 1 || a.BasisPoints > 10000 {
			return ErrDefinition
		}
		amount, _ := scaled(discountSum(s.balance), a.BasisPoints, 10000)
		effect.cuts = allocate(min(amount, cap), s.balance)
	case "fixed_per_item":
		if a.AmountMinor <= 0 {
			return ErrDefinition
		}
		for i, b := range s.balance {
			n := s.Cart.Lines[i].Quantity
			effect.cuts[i] = b
			if a.AmountMinor <= b/n {
				effect.cuts[i] = a.AmountMinor * n
			}
		}
		effect.cuts = allocate(cap, effect.cuts)
	}
	return nil
}
