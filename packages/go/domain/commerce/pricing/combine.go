package pricing

import (
	"cmp"
	"context"

	"math"
	"tabcommerce.io/domain/commerce/pricing/expr"
)

func discountSum(amounts []int64) int64 {
	var n int64
	for _, a := range amounts {
		n += a
	}
	return n
}
func (a DiscountAllocation) saving() int64 { return a.ShippingMinor + discountSum(a.LineMinor) }
func orderRules(a, b DiscountRule) int {
	return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.ID, b.ID))
}

// QuoteDiscounts settles rules using the snapshot's merchandise and shipping amounts.
func QuoteDiscounts(cart DiscountSnapshot, rules []DiscountRule) ([]DiscountAllocation, error) {
	q, err := QuoteDiscountCart(cart, rules, nil)
	return q.Allocations, err
}

// QuoteDiscountsByPayable compares alternatives using their final checkout total.
func QuoteDiscountsByPayable(cart DiscountSnapshot, rules []DiscountRule, payable func([]DiscountAllocation) (int64, error)) ([]DiscountAllocation, error) {
	if payable == nil {
		return nil, ErrPromotionFacts
	}
	q, err := QuoteDiscountCart(cart, rules, func(q ActionQuote) (int64, error) { return payable(q.Allocations) })
	return q.Allocations, err
}

// QuoteDiscountCart evaluates conditions on the paid cart, settles each alternative
// independently and returns the winning expanded snapshot. A checkout callback must
// settle tax and delivery on the trial's own lines, including any ordinary gift lines.
func QuoteDiscountCart(cart DiscountSnapshot, rules []DiscountRule, payable func(ActionQuote) (int64, error)) (ActionQuote, error) {
	return QuoteDiscountCartContext(context.Background(), cart, rules, payable)
}

// QuoteDiscountCartContext evaluates CEL against the original quote and observes request cancellation.
func QuoteDiscountCartContext(ctx context.Context, cart DiscountSnapshot, rules []DiscountRule, payable func(ActionQuote) (int64, error)) (ActionQuote, error) {
	if payable == nil {
		payable = snapshotPayable
	}
	type candidate struct {
		rule     DiscountRule
		due      int64
		realized bool
	}
	better := func(a, b candidate) bool {
		if a.due != b.due {
			return a.due < b.due
		}
		if a.realized != b.realized {
			return a.realized
		}
		return orderRules(a.rule, b.rule) < 0
	}
	groups := map[string]candidate{}
	candidates := make([]candidate, 0, len(rules))
	ids := map[int64]bool{}
	var facts *expr.Snapshot
	for _, r := range rules {
		version := r.Definition.definition.Version
		if r.ID < 1 || ids[r.ID] || r.CapMinor < 0 || (version != 1 && version != DefinitionVersion) {
			return ActionQuote{}, ErrDefinition
		}
		ids[r.ID] = true
		if r.Expression != nil {
			if facts == nil {
				snap := cart.expressionFacts()
				facts = &snap
			}
			if !DiscountExpressionEligible(ctx, r.Expression, *facts) {
				continue
			}
		}
		ok, err := r.Definition.definition.Condition.matches(cart)
		if err != nil {
			return ActionQuote{}, err
		}
		if !ok || len(cart.Lines) == 0 {
			continue
		}
		c := candidate{rule: r}
		if r.ExclusiveGroup != "" || !r.Combinable {
			trial, err := QuoteCartActions(cart, cart.ActionFacts, []CartAction{r.cartAction()})
			if err != nil {
				return ActionQuote{}, err
			}
			if len(trial.Allocations) == 0 && len(trial.Shortfalls) == 0 {
				continue
			}
			c.realized = len(trial.Allocations) > 0
			c.due, err = payable(trial)
			if err != nil {
				return ActionQuote{}, err
			}
		}
		if r.ExclusiveGroup == "" {
			candidates = append(candidates, c)
			continue
		}
		old, exists := groups[r.ExclusiveGroup]
		if !exists || better(c, old) {
			groups[r.ExclusiveGroup] = c
		}
	}
	for _, c := range groups {
		candidates = append(candidates, c)
	}
	var single candidate
	actions := make([]CartAction, 0, len(candidates))
	for _, c := range candidates {
		if c.rule.Combinable {
			actions = append(actions, c.rule.cartAction())
			continue
		}
		if single.rule.ID == 0 || better(c, single) {
			single = c
		}
	}
	stack, err := QuoteCartActions(cart, cart.ActionFacts, actions)
	if err != nil {
		return ActionQuote{}, err
	}
	if single.rule.ID != 0 {
		due, err := payable(stack)
		if err != nil {
			return ActionQuote{}, err
		}
		// A fully discounted gift can keep the payable total exactly unchanged.
		if single.due < due || single.due == due && len(stack.Allocations) == 0 {
			return QuoteCartActions(cart, cart.ActionFacts, []CartAction{single.rule.cartAction()})
		}
	}
	return stack, nil
}

func snapshotPayable(q ActionQuote) (int64, error) {
	// Start from the paid cart plus the selected delivery charge. The appended
	// gift lines are fully discounted and have zero net contribution.
	paid := q.Cart.ShippingMinor
	for _, l := range q.Cart.Lines {
		if l.BaseMinor > math.MaxInt64-paid {
			return 0, ErrPromotionFacts
		}
		paid += l.BaseMinor
	}
	for _, a := range q.Allocations {
		paid -= a.saving()
	}
	return paid, nil
}

// RequiresShipping reports whether evaluating this action needs the selected delivery price.
func (d CompiledDefinition) RequiresShipping() bool {
	return d.definition.Action.Kind == "free_shipping" || d.definition.Action.Kind == "shipping_offer"
}

// AllocatedPromotions carries the selected debits into native tax settlement.
func AllocatedPromotions(allocations []DiscountAllocation) PromotionQuote {
	q := PromotionQuote{}
	for _, a := range allocations {
		q.Applied = append(q.Applied, PromotionOffer{PromotionCandidate: PromotionCandidate{ID: a.RuleID}, LineMinor: a.LineMinor, ShippingMinor: a.ShippingMinor})
	}
	return q
}
