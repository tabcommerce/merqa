package proptest

import (
	"cmp"
	"errors"
	"slices"
)

// LargestRemainder splits total over bases in proportion: each share is floored, and the
// leftover units go one each to the shares with the largest fractional part, ties to the lower
// index. It is the canonical method of the discount contract (lane index §5) and the yardstick
// for property ②.
func LargestRemainder(total int64, bases []int64) ([]int64, error) {
	out := make([]int64, len(bases))
	var sum int64
	for _, b := range bases {
		if b < 0 {
			return nil, errors.New("negative base")
		}
		sum += b
	}
	if total < 0 || total > sum {
		return nil, errors.New("total outside [0, sum of bases]")
	}
	if total == 0 {
		return out, nil
	}
	rem := make([]int64, len(bases))
	left := total
	for i, b := range bases {
		out[i] = total * b / sum
		rem[i] = total * b % sum
		left -= out[i]
	}
	order := make([]int, len(bases))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(rem[b], rem[a]) })
	for _, i := range order[:left] {
		out[i]++
	}
	return out, nil
}

// fault switches one deliberate defect into the reference model. Tests use faults to prove each
// checker rejects the class of bug it guards.
type fault int

const (
	faultNone                 fault = iota
	faultLastWins                   // combinable stack keeps only the last rule's discount
	faultFloorOnly                  // allocation drops the leftover units
	faultLeftoverFirst              // leftover units go to the first lines, not the largest remainders
	faultUncappedFixed              // fixed amounts are not limited to the target base
	faultCeilTaxAfter               // tax after discount rounds up while tax before rounds down
	faultInputOrder                 // stack applies rules in input order
	faultIgnoreCap                  // caps are ignored
	faultIgnoreGroups               // exclusive groups and non-combinable rules are ignored
	faultRefundPerStep              // each refund step is floored on its own
	faultRefundRoundUpPerStep       // each refund step is rounded up on its own
	faultBestByDiscount             // "best for the customer" compares discount amounts, not payable totals
	faultAttrForgets                // the step's attribution replaces what was attributed before instead of adding to it
	faultAttrRoundUp                // the cumulative discount share is rounded up
)

type reference struct{ fault fault }

// Reference is the model engine the gate proves itself against. It follows lane index §5:
// a rule's amount is floor(base × bp / 10000) or min(amount, base), then min(…, cap), split by
// LargestRemainder over the target lines' remaining bases; each exclusive group keeps its best
// rule; each non-combinable rule stands alone; combinable rules apply by priority on what is
// left; the option with the lowest payable total wins. Line tax is floor(net × rate / 10000).
func Reference() Engine { return reference{} }

// ReferenceAllocator is LargestRemainder as an Allocator.
func ReferenceAllocator() Allocator { return reference{}.allocate }

// ReferenceRefunder refunds by cumulative floor: units refunded so far × paid / quantity.
func ReferenceRefunder() Refunder { return reference{} }

// ReferenceDiscountRefunder attributes the cumulative share of the line's discount, rounded down,
// that its refunded money bears, spread over the rules' unattributed remainders by largest remainder.
func ReferenceDiscountRefunder() DiscountRefunder { return reference{}.attribute }

func (m reference) attribute(paid, refunded int64, amounts, previous []int64) ([]int64, error) {
	if paid < 0 || refunded < 0 || refunded > paid || len(amounts) != len(previous) {
		return nil, errors.New("refund outside what the line paid")
	}
	var total, done int64
	left := make([]int64, len(amounts))
	for i, a := range amounts {
		total, done, left[i] = total+a, done+previous[i], a-previous[i]
	}
	target := int64(0)
	if paid > 0 {
		switch m.fault {
		case faultAttrRoundUp:
			target = (total*refunded + paid - 1) / paid
		default:
			target = total * refunded / paid
		}
	}
	target = min(max(target, done), total)
	cuts, err := LargestRemainder(target-done, left)
	if err != nil {
		return nil, err
	}
	for i := range cuts {
		if m.fault != faultAttrForgets {
			cuts[i] += previous[i]
		}
	}
	return cuts, nil
}

func (m reference) allocate(total int64, bases []int64) ([]int64, error) {
	switch m.fault {
	case faultFloorOnly, faultLeftoverFirst:
		out := make([]int64, len(bases))
		var sum int64
		for _, b := range bases {
			sum += b
		}
		if sum == 0 {
			return out, nil
		}
		left := total
		for i, b := range bases {
			out[i] = total * b / sum
			left -= out[i]
		}
		for i := 0; m.fault == faultLeftoverFirst && left > 0; i++ {
			if bases[i] > out[i] {
				out[i]++
				left--
			}
		}
		return out, nil
	}
	return LargestRemainder(total, bases)
}

func hasTag(tags []string, tag string) bool { return slices.Contains(tags, tag) }

func (m reference) eligible(in Input, r Rule) bool {
	if r.Currency != "" && r.Currency != in.Cart.Currency {
		return false
	}
	c := r.Customer
	switch c.Mode {
	case TagAny:
		return slices.ContainsFunc(c.Tags, func(t string) bool { return hasTag(in.Customer.Tags, t) })
	case TagAll:
		return !slices.ContainsFunc(c.Tags, func(t string) bool { return !hasTag(in.Customer.Tags, t) })
	case TagNone:
		return !slices.ContainsFunc(c.Tags, func(t string) bool { return hasTag(in.Customer.Tags, t) })
	}
	return true
}

func targets(r Rule, l Line) bool {
	t := r.Target
	return (t.ProductTag == "" || hasTag(l.ProductTags, t.ProductTag)) &&
		(t.Vendor == "" || t.Vendor == l.Vendor) &&
		(len(t.VariantIDs) == 0 || slices.Contains(t.VariantIDs, l.VariantID))
}

// apply runs rules in the given order over remaining (mutated) and returns what each took.
func (m reference) apply(in Input, rules []Rule, remaining []int64) ([]Applied, error) {
	var out []Applied
	for i, r := range rules {
		bases := make([]int64, len(remaining))
		var base int64
		for j, l := range in.Cart.Lines {
			if targets(r, l) {
				bases[j] = remaining[j]
				base += remaining[j]
			}
		}
		if base == 0 {
			continue
		}
		var amount int64
		switch r.Action.Kind {
		case PercentOff:
			amount = base * r.Action.PercentBP / 10000
		case FixedOff:
			amount = r.Action.AmountMinor
			if m.fault != faultUncappedFixed {
				amount = min(amount, base)
			}
		}
		if r.CapMinor > 0 && m.fault != faultIgnoreCap {
			amount = min(amount, r.CapMinor)
		}
		if amount == 0 {
			continue
		}
		alloc, err := m.allocate(min(amount, base), bases)
		if err != nil {
			return nil, err
		}
		if amount > base { // faultUncappedFixed: the excess lands on the first target line
			alloc[slices.IndexFunc(bases, func(b int64) bool { return b > 0 })] += amount - base
		}
		var got int64
		for j := range alloc {
			remaining[j] -= alloc[j]
			got += alloc[j]
		}
		if m.fault == faultLastWins && i < len(rules)-1 {
			// Undo: only the last rule's discount survives.
			for j := range alloc {
				remaining[j] += alloc[j]
			}
			continue
		}
		out = append(out, Applied{RuleID: r.ID, Amount: got, Bases: bases, Allocation: alloc})
	}
	return out, nil
}

func byPriority(a, b Rule) int {
	if c := cmp.Compare(b.Priority, a.Priority); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

func (m reference) price(in Input, rules []Rule) (Result, error) {
	n := len(in.Cart.Lines)
	remaining := make([]int64, n)
	for i, l := range in.Cart.Lines {
		remaining[i] = l.Base()
	}
	applied, err := m.apply(in, rules, remaining)
	if err != nil {
		return Result{}, err
	}
	res := Result{Applied: applied, Lines: make([]LineResult, n)}
	for i, l := range in.Cart.Lines {
		lr := LineResult{Base: l.Base(), Net: remaining[i]}
		lr.Discount = lr.Base - lr.Net
		lr.TaxBefore = lr.Base * l.TaxRateBP / 10000
		lr.Tax = lr.Net * l.TaxRateBP / 10000
		if m.fault == faultCeilTaxAfter && lr.Discount > 0 {
			lr.Tax = (lr.Net*l.TaxRateBP + 9999) / 10000
		}
		res.Lines[i] = lr
		res.Subtotal += lr.Base
		res.Discount += lr.Discount
		res.Tax += lr.Tax
	}
	res.Total = res.Subtotal - res.Discount + res.Tax
	return res, nil
}

// better reports whether a beats b for the customer: lower payable total, then more discount.
func (m reference) better(a, b Result) bool {
	if m.fault == faultBestByDiscount && a.Discount != b.Discount {
		return a.Discount > b.Discount
	}
	if a.Total != b.Total {
		return a.Total < b.Total
	}
	return a.Discount > b.Discount
}

func (m reference) Quote(in Input) (Result, error) {
	var stack, alone []Rule
	best := map[string]Rule{}
	bestRes := map[string]Result{}
	for _, r := range in.Rules {
		if !m.eligible(in, r) {
			continue
		}
		switch {
		case m.fault == faultIgnoreGroups:
			stack = append(stack, r)
		case !r.Combinable:
			alone = append(alone, r)
		case r.ExclusiveGroup == "":
			stack = append(stack, r)
		default:
			res, err := m.price(in, []Rule{r})
			if err != nil {
				return Result{}, err
			}
			cur, ok := best[r.ExclusiveGroup]
			if !ok || m.better(res, bestRes[r.ExclusiveGroup]) || (!m.better(bestRes[r.ExclusiveGroup], res) && byPriority(r, cur) < 0) {
				best[r.ExclusiveGroup], bestRes[r.ExclusiveGroup] = r, res
			}
		}
	}
	for _, r := range best {
		stack = append(stack, r)
	}
	if m.fault != faultInputOrder {
		slices.SortFunc(stack, byPriority)
	} else {
		slices.SortStableFunc(stack, func(a, b Rule) int {
			return cmp.Compare(slices.IndexFunc(in.Rules, func(r Rule) bool { return r.ID == a.ID }),
				slices.IndexFunc(in.Rules, func(r Rule) bool { return r.ID == b.ID }))
		})
	}
	slices.SortFunc(alone, byPriority)
	win, err := m.price(in, stack)
	if err != nil {
		return Result{}, err
	}
	for _, r := range alone {
		res, err := m.price(in, []Rule{r})
		if err != nil {
			return Result{}, err
		}
		if m.better(res, win) {
			win = res
		}
	}
	return win, nil
}

func (m reference) Refund(cart Cart, priced Result, steps []RefundStep) ([]int64, error) {
	done := make([]int64, len(cart.Lines))
	out := make([]int64, len(steps))
	for i, s := range steps {
		if s.Line < 0 || s.Line >= len(cart.Lines) || s.Quantity <= 0 || done[s.Line]+s.Quantity > cart.Lines[s.Line].Quantity {
			return nil, errors.New("refund step outside the order")
		}
		qty := cart.Lines[s.Line].Quantity
		lr := priced.Lines[s.Line]
		paid := lr.Net + lr.Tax
		switch m.fault {
		case faultRefundPerStep:
			out[i] = paid * s.Quantity / qty
		case faultRefundRoundUpPerStep:
			out[i] = (paid*s.Quantity + qty - 1) / qty
		default:
			out[i] = paid*(done[s.Line]+s.Quantity)/qty - paid*done[s.Line]/qty
		}
		done[s.Line] += s.Quantity
	}
	return out, nil
}
