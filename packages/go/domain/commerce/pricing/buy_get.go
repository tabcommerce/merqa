package pricing

import (
	"cmp"
	"math/big"
	"slices"
)

type PromotionBuyGet struct {
	Buy, Get, Percent, MaxUses int64
	Products, Collections      []int64 // both empty means same scope as buy
}

func (r PromotionRule) buyGetCuts(c PromotionCart, left []int64, buys []bool) ([]int64, error) {
	b := r.BuyGet
	if b == nil || b.Buy < 1 || b.Buy > 100 || b.Get < 1 || b.Get > 100 || b.Percent < 1 || b.Percent > 100 || b.MaxUses < 0 || b.MaxUses > 1000 {
		return nil, ErrPromotionFacts
	}
	getScope := r
	getScope.Products = b.Products
	getScope.Collections = b.Collections
	var buy, get, union int64
	var order []int
	for i, l := range c.Lines {
		g := buys[i]
		if len(b.Products)+len(b.Collections) > 0 {
			var err error
			g, err = getScope.includes(l)
			if err != nil {
				return nil, err
			}
		}
		if buys[i] {
			buy += l.Quantity
		}
		if g {
			get += l.Quantity
			order = append(order, i)
		}
		if buys[i] || g {
			union += l.Quantity
		}
	}
	uses := min(buy/b.Buy, get/b.Get, union/(b.Buy+b.Get))
	if b.MaxUses > 0 {
		uses = min(uses, b.MaxUses)
	}
	need, spare := uses*b.Get, buy-uses*b.Buy
	slices.SortStableFunc(order, func(i, j int) int { return cmp.Compare(c.Lines[i].UnitMinor, c.Lines[j].UnitMinor) })
	cuts := make([]int64, len(left))
	fractions := make([]*big.Rat, len(left))
	total := new(big.Rat)
	var partial []int
	for _, i := range order {
		if need == 0 {
			break
		}
		l := c.Lines[i]
		take := min(l.Quantity, need)
		if buys[i] {
			take = min(take, spare)
			spare -= take
		}
		if take == 0 {
			continue
		}
		need -= take
		base := l.UnitMinor * l.Quantity
		if c.Sequential {
			base = left[i]
		}
		num, den := base*take*b.Percent, l.Quantity*100
		cuts[i] = min(left[i], num/den)
		if num%den != 0 && cuts[i] < left[i] {
			fractions[i] = big.NewRat(num%den, den)
			total.Add(total, fractions[i])
			partial = append(partial, i)
		}
	}
	// Distribute the rounded sum of fractional minor units. Tie by original
	// line position, even when the cheaper items were visited in another order.
	extra := new(big.Int).Quo(total.Num(), total.Denom())
	awardRemainders(cuts, partial, extra.Int64(), func(i, j int) int { return fractions[j].Cmp(fractions[i]) })
	return cuts, nil
}

// buyGetUnits reserves the cheapest eligible reward units before claiming
// distinct qualifying units from the same scope in cart order.
func (s *actionState) buyGetUnits(a CartAction, eligible []int64) ([]int64, []int64) {
	uses := discountSum(eligible) / (a.Buy + a.Get)
	if a.MaxUses > 0 {
		uses = min(uses, a.MaxUses)
	}
	order := make([]int, 0, len(eligible))
	for i, n := range eligible {
		if n > 0 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(i, j int) int {
		x, y := s.Cart.Lines[i], s.Cart.Lines[j]
		return cmp.Compare(x.BaseMinor*y.Quantity, y.BaseMinor*x.Quantity)
	})
	take := make([]int64, len(eligible))
	need := a.Get * uses
	for _, i := range order {
		take[i] = min(need, eligible[i])
		need -= take[i]
	}
	bases := s.values(take)
	amount, _ := scaled(discountSum(bases), a.BasisPoints, 10000)
	claimUnits(take, eligible, a.Buy*uses)
	return take, allocate(amount, bases)
}

func (s *actionState) buyGet(a CartAction, eligible []int64, e *actionEffect) error {
	if a.Buy < 1 || a.Buy > 1_000_000 || a.Get < 1 || a.Get > 1_000_000 || a.MaxUses < 0 || a.BasisPoints < 1 || a.BasisPoints > 10000 {
		return ErrDefinition
	}
	e.take, e.cuts = s.buyGetUnits(a, eligible)
	return nil
}
