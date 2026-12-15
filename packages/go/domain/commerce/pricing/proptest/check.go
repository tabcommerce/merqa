package proptest

import (
	"fmt"
	"reflect"
	"slices"
)

// Property judges one generated input. r supplies any extra randomness (shuffles, refund steps)
// and is reseeded identically when the shrinker replays a candidate.
type Property func(in Input, r *Rand) error

func ruleByID(in Input, id int64) (Rule, bool) {
	i := slices.IndexFunc(in.Rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return Rule{}, false
	}
	return in.Rules[i], true
}

// WellFormed checks that a result is internally consistent, so the properties below read
// meaningful numbers: line arithmetic, per-rule allocations summing to line discounts, totals.
func WellFormed(in Input, res Result) error {
	n := len(in.Cart.Lines)
	if len(res.Lines) != n {
		return fmt.Errorf("result has %d lines, cart has %d", len(res.Lines), n)
	}
	perLine := make([]int64, n)
	seen := map[int64]bool{}
	for _, a := range res.Applied {
		if _, ok := ruleByID(in, a.RuleID); !ok || seen[a.RuleID] {
			return fmt.Errorf("applied rule %d is unknown or repeated", a.RuleID)
		}
		seen[a.RuleID] = true
		if len(a.Bases) != n || len(a.Allocation) != n {
			return fmt.Errorf("rule %d: bases/allocation must have one entry per line", a.RuleID)
		}
		var sum int64
		for j, x := range a.Allocation {
			sum += x
			perLine[j] += x
		}
		if sum != a.Amount {
			return fmt.Errorf("rule %d: allocation sums to %d, amount is %d", a.RuleID, sum, a.Amount)
		}
	}
	var sub, disc, tax int64
	for i, lr := range res.Lines {
		if lr.Base != in.Cart.Lines[i].Base() {
			return fmt.Errorf("line %d: base %d, want quantity × unit = %d", i, lr.Base, in.Cart.Lines[i].Base())
		}
		if lr.Net != lr.Base-lr.Discount {
			return fmt.Errorf("line %d: net %d != base %d - discount %d", i, lr.Net, lr.Base, lr.Discount)
		}
		if lr.Discount != perLine[i] {
			return fmt.Errorf("line %d: discount %d, applied rules allocate %d", i, lr.Discount, perLine[i])
		}
		sub, disc, tax = sub+lr.Base, disc+lr.Discount, tax+lr.Tax
	}
	if res.Subtotal != sub || res.Discount != disc || res.Tax != tax || res.Total != sub-disc+tax {
		return fmt.Errorf("totals %d/%d/%d/%d do not add up from lines (%d/%d/%d)", res.Subtotal, res.Discount, res.Tax, res.Total, sub, disc, tax)
	}
	return nil
}

func quote(e Engine, in Input) (Result, error) {
	res, err := e.Quote(in)
	if err != nil {
		return Result{}, fmt.Errorf("quote: %w", err)
	}
	if err := WellFormed(in, res); err != nil {
		return Result{}, fmt.Errorf("malformed result: %w", err)
	}
	return res, nil
}

// Monotone is property ①: dropping one combinable rule outside any exclusive group never lowers
// the payable total by more than the rounding slack. Rules in a group or marked non-combinable are
// outside the domain.
//
// The slack is one minor unit per other rule in the input. The §5 rounding contract floors each
// rule's amount before the largest-remainder split, so a rule that shrinks a later percentage's
// base can cost that percentage a unit that a saturating fixed rule then cannot win back
// (TestMonotoneRoundingSlackIsReal pins the smallest case). In exact arithmetic the property is
// strict; any loss beyond one unit per other rule is a real defect.
func Monotone(e Engine) Property {
	return func(in Input, _ *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		slack := int64(len(in.Rules) - 1)
		for i, r := range in.Rules {
			if r.ExclusiveGroup != "" || !r.Combinable {
				continue
			}
			less := in.Clone()
			less.Rules = slices.Delete(less.Rules, i, i+1)
			got, err := quote(e, less)
			if err != nil {
				return err
			}
			if got.Total < res.Total-slack {
				return fmt.Errorf("dropping rule %d lowered the total from %d to %d, beyond the rounding slack of %d", r.ID, res.Total, got.Total, slack)
			}
		}
		return nil
	}
}

// Conserved is property ② on an engine: every applied rule's allocation is exactly the
// largest-remainder split of its amount over its bases (sum conserved, remainder ties to the
// lower line index).
func Conserved(e Engine) Property {
	return func(in Input, _ *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		for _, a := range res.Applied {
			want, err := LargestRemainder(a.Amount, a.Bases)
			if err != nil {
				return fmt.Errorf("rule %d: amount %d over bases %v: %w", a.RuleID, a.Amount, a.Bases, err)
			}
			if !slices.Equal(a.Allocation, want) {
				return fmt.Errorf("rule %d: allocation %v, largest remainder gives %v", a.RuleID, a.Allocation, want)
			}
		}
		return nil
	}
}

// AllocationCase is a raw input for an Allocator.
type AllocationCase struct {
	Total int64   `json:"total"`
	Bases []int64 `json:"bases"`
}

// GenAllocation draws bases with frequent ties and zeros and a total within their sum.
func GenAllocation(r *Rand) AllocationCase {
	n := int(r.between(1, 8))
	c := AllocationCase{Bases: make([]int64, n)}
	var sum int64
	for i := range c.Bases {
		switch r.IntN(4) {
		case 0:
			c.Bases[i] = 0
		case 1:
			c.Bases[i] = r.between(1, 3)
		default:
			c.Bases[i] = r.between(1, 100000)
		}
		sum += c.Bases[i]
	}
	if sum > 0 {
		c.Total = r.between(0, sum)
	}
	return c
}

// ConservedAllocation is property ② on an allocator alone.
func ConservedAllocation(alloc Allocator, c AllocationCase) error {
	got, err := alloc(c.Total, c.Bases)
	if err != nil {
		return fmt.Errorf("allocate %d over %v: %w", c.Total, c.Bases, err)
	}
	var sum int64
	for _, x := range got {
		sum += x
	}
	if sum != c.Total {
		return fmt.Errorf("allocate %d over %v: shares %v sum to %d", c.Total, c.Bases, got, sum)
	}
	want, _ := LargestRemainder(c.Total, c.Bases)
	if !slices.Equal(got, want) {
		return fmt.Errorf("allocate %d over %v: shares %v, largest remainder gives %v", c.Total, c.Bases, got, want)
	}
	return nil
}

// LineBound is property ③: no line and no rule share takes more than its base, none is
// negative, and the order discount stays within the subtotal.
func LineBound(e Engine) Property {
	return func(in Input, _ *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		for i, lr := range res.Lines {
			if lr.Discount < 0 || lr.Discount > lr.Base {
				return fmt.Errorf("line %d: discount %d outside [0, base %d]", i, lr.Discount, lr.Base)
			}
		}
		for _, a := range res.Applied {
			for j := range a.Allocation {
				if a.Allocation[j] < 0 || a.Allocation[j] > a.Bases[j] || a.Bases[j] > res.Lines[j].Base {
					return fmt.Errorf("rule %d line %d: share %d over base %d (line base %d)", a.RuleID, j, a.Allocation[j], a.Bases[j], res.Lines[j].Base)
				}
			}
		}
		if res.Discount > res.Subtotal {
			return fmt.Errorf("discount %d exceeds subtotal %d", res.Discount, res.Subtotal)
		}
		return nil
	}
}

// TaxBound is property ④: tax after discount is never negative and never above the tax on the
// undiscounted base, line by line.
func TaxBound(e Engine) Property {
	return func(in Input, _ *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		for i, lr := range res.Lines {
			if lr.Tax < 0 || lr.TaxBefore < 0 || lr.Tax > lr.TaxBefore {
				return fmt.Errorf("line %d: tax %d outside [0, tax before discount %d]", i, lr.Tax, lr.TaxBefore)
			}
		}
		return nil
	}
}

// OrderFree is property ⑤: shuffling the rule input leaves the result identical to the cent,
// including which rules applied and in what order.
func OrderFree(e Engine) Property {
	return func(in Input, r *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		for range 3 {
			shuffled := in.Clone()
			r.Shuffle(len(shuffled.Rules), func(i, j int) { shuffled.Rules[i], shuffled.Rules[j] = shuffled.Rules[j], shuffled.Rules[i] })
			got, err := quote(e, shuffled)
			if err != nil {
				return err
			}
			if d := Diff(res, got); d != "" {
				return fmt.Errorf("rule order %v changed the result: %s", ids(shuffled.Rules), d)
			}
		}
		return nil
	}
}

func ids(rules []Rule) []int64 {
	out := make([]int64, len(rules))
	for i, r := range rules {
		out[i] = r.ID
	}
	return out
}

// CapHolds is property ⑥: an applied capped rule never takes more than its cap; and when it is
// the only rule, it takes exactly min(uncapped amount, cap).
func CapHolds(e Engine) Property {
	return func(in Input, _ *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		for _, a := range res.Applied {
			if r, _ := ruleByID(in, a.RuleID); r.CapMinor > 0 && a.Amount > r.CapMinor {
				return fmt.Errorf("rule %d took %d over its cap %d", r.ID, a.Amount, r.CapMinor)
			}
		}
		if len(in.Rules) != 1 || in.Rules[0].CapMinor == 0 {
			return nil
		}
		free := in.Clone()
		free.Rules[0].CapMinor = 0
		uncapped, err := quote(e, free)
		if err != nil {
			return err
		}
		if want := min(uncapped.Discount, in.Rules[0].CapMinor); res.Discount != want {
			return fmt.Errorf("single rule %d: discount %d, want min(uncapped %d, cap %d) = %d", in.Rules[0].ID, res.Discount, uncapped.Discount, in.Rules[0].CapMinor, want)
		}
		return nil
	}
}

// ExclusiveAtMostOne is property ⑦: at most one rule per exclusive group applies, a
// non-combinable rule applies alone, and when every rule sits in one group the result is at least
// as good for the customer as any single member.
func ExclusiveAtMostOne(e Engine) Property {
	return func(in Input, _ *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		perGroup := map[string][]int64{}
		for _, a := range res.Applied {
			r, _ := ruleByID(in, a.RuleID)
			if !r.Combinable && len(res.Applied) > 1 {
				return fmt.Errorf("non-combinable rule %d applied with %v", r.ID, appliedIDs(res))
			}
			if r.ExclusiveGroup != "" {
				perGroup[r.ExclusiveGroup] = append(perGroup[r.ExclusiveGroup], r.ID)
			}
		}
		for g, members := range perGroup {
			if len(members) > 1 {
				return fmt.Errorf("exclusive group %q applied %v", g, members)
			}
		}
		if len(in.Rules) == 0 || slices.ContainsFunc(in.Rules, func(r Rule) bool {
			return r.ExclusiveGroup != in.Rules[0].ExclusiveGroup || r.ExclusiveGroup == "" || !r.Combinable
		}) {
			return nil
		}
		for _, r := range in.Rules {
			one := in.Clone()
			one.Rules = []Rule{r}
			alone, err := quote(e, one)
			if err != nil {
				return err
			}
			if alone.Total < res.Total {
				return fmt.Errorf("group result total %d is worse than rule %d alone (%d)", res.Total, r.ID, alone.Total)
			}
		}
		return nil
	}
}

// lineAllocations lists what each applied rule allocated to one line, in applied order.
func lineAllocations(res Result, line int) []int64 {
	out := make([]int64, len(res.Applied))
	for k, a := range res.Applied {
		out[k] = a.Allocation[line]
	}
	return out
}

// attributionFollowsMoney checks one attribution step of property ⑧ (see RefundsSumToPaid).
func attributionFollowsMoney(paid, refunded int64, amounts, before, after []int64) error {
	if len(after) != len(amounts) {
		return fmt.Errorf("attribution has %d entries for %d rules", len(after), len(amounts))
	}
	var total, sum int64
	for k, a := range amounts {
		if after[k] < before[k] || after[k] > a {
			return fmt.Errorf("rule %d attributes %d back (was %d) of %d allocated", k, after[k], before[k], a)
		}
		total, sum = total+a, sum+after[k]
	}
	if paid == 0 {
		return nil // a line that paid nothing returns no money to attribute
	}
	if sum*paid > total*refunded || total*refunded >= (sum+1)*paid {
		return fmt.Errorf("attributes %d of %d discount back for %d of %d paid, want the share rounded down", sum, total, refunded, paid)
	}
	if refunded == paid && sum != total {
		return fmt.Errorf("refunded in full, attributes %d of %d back", sum, total)
	}
	return nil
}

func appliedIDs(res Result) []int64 {
	out := make([]int64, len(res.Applied))
	for i, a := range res.Applied {
		out[i] = a.RuleID
	}
	return out
}

// RefundsSumToPaid is property ⑧: partial refunds are never negative, never take a line past
// what it paid (net plus tax), and refunding every unit returns exactly what was paid. With attr,
// every step also attributes the line's refunded money back to the rules allocated to it: per rule
// the attribution never goes down and never passes the allocation; the line's attribution is its
// discount's share of the refunded money rounded down (attributed × paid ≤ discount × refunded <
// (attributed + 1) × paid, so it neither runs ahead of the money nor drifts behind it); a line
// refunded in full has its whole allocation back; refunding past what was paid is refused.
func RefundsSumToPaid(e Engine, rf Refunder, attr DiscountRefunder) Property {
	return func(in Input, r *Rand) error {
		res, err := quote(e, in)
		if err != nil {
			return err
		}
		steps := GenRefundSteps(r, in.Cart, r.chance(0.6))
		got, err := rf.Refund(in.Cart, res, steps)
		if err != nil {
			return fmt.Errorf("refund %v: %w", steps, err)
		}
		if len(got) != len(steps) {
			return fmt.Errorf("refund returned %d amounts for %d steps", len(got), len(steps))
		}
		units := make([]int64, len(in.Cart.Lines))
		back := make([]int64, len(in.Cart.Lines))
		attributed := make([][]int64, len(in.Cart.Lines))
		for i, s := range steps {
			units[s.Line] += s.Quantity
			back[s.Line] += got[i]
			paid := res.Lines[s.Line].Net + res.Lines[s.Line].Tax
			if got[i] < 0 || back[s.Line] > paid {
				return fmt.Errorf("steps %v: step %d refunds %d, line %d now %d of %d paid", steps, i, got[i], s.Line, back[s.Line], paid)
			}
			if attr == nil {
				continue
			}
			amounts := lineAllocations(res, s.Line)
			if attributed[s.Line] == nil {
				attributed[s.Line] = make([]int64, len(amounts))
			}
			next, err := attr(paid, back[s.Line], amounts, attributed[s.Line])
			if err != nil {
				return fmt.Errorf("steps %v: step %d attributes line %d (%d of %d paid, allocations %v): %w", steps, i, s.Line, back[s.Line], paid, amounts, err)
			}
			if err := attributionFollowsMoney(paid, back[s.Line], amounts, attributed[s.Line], next); err != nil {
				return fmt.Errorf("steps %v: step %d, line %d: %w", steps, i, s.Line, err)
			}
			attributed[s.Line] = next
		}
		for i := range in.Cart.Lines {
			paid := res.Lines[i].Net + res.Lines[i].Tax
			if amounts := lineAllocations(res, i); attr != nil && len(amounts) > 0 {
				if _, err := attr(paid, paid+1, amounts, make([]int64, len(amounts))); err == nil {
					return fmt.Errorf("line %d: attributing %d refunded of %d paid was accepted", i, paid+1, paid)
				}
			}
		}
		for i, l := range in.Cart.Lines {
			paid := res.Lines[i].Net + res.Lines[i].Tax
			if units[i] == l.Quantity && back[i] != paid {
				return fmt.Errorf("steps %v: line %d fully refunded %d, paid %d", steps, i, back[i], paid)
			}
		}
		return nil
	}
}

// Diff describes the first difference between two results, or "" when equal to the cent.
func Diff(a, b Result) string {
	if reflect.DeepEqual(normal(a), normal(b)) {
		return ""
	}
	if a.Total != b.Total || a.Discount != b.Discount || a.Tax != b.Tax || a.Subtotal != b.Subtotal {
		return fmt.Sprintf("totals %d/%d/%d/%d vs %d/%d/%d/%d", a.Subtotal, a.Discount, a.Tax, a.Total, b.Subtotal, b.Discount, b.Tax, b.Total)
	}
	for i := range min(len(a.Lines), len(b.Lines)) {
		if a.Lines[i] != b.Lines[i] {
			return fmt.Sprintf("line %d: %+v vs %+v", i, a.Lines[i], b.Lines[i])
		}
	}
	return fmt.Sprintf("applied %+v vs %+v", a.Applied, b.Applied)
}

// normal maps nil and empty slices together so JSON-decoded and in-process results compare.
func normal(r Result) Result {
	if len(r.Applied) == 0 {
		r.Applied = nil
	}
	if len(r.Lines) == 0 {
		r.Lines = nil
	}
	return r
}
