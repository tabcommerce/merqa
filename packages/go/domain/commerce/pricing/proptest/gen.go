package proptest

import (
	"math/rand/v2"
	"slices"
)

var (
	customerTags = []string{"vip", "wholesale", "new", "eu"}
	productTags  = []string{"sale", "summer", "bundle", "clearance"}
	vendors      = []string{"acme", "globex", "initech"}
	taxRates     = []int64{0, 500, 825, 1000, 2000}
	percents     = []int64{1, 333, 1000, 1250, 2500, 5000, 9999, 10000}
	groups       = []string{"g1", "g2"}
)

// Rand is the deterministic source every generator draws from.
type Rand struct{ *rand.Rand }

// NewRand seeds a generator; the same seed always yields the same inputs.
func NewRand(seed int64) *Rand {
	return &Rand{rand.New(rand.NewPCG(uint64(seed), 0x9e3779b97f4a7c15))}
}

func (r *Rand) between(lo, hi int64) int64 { return lo + r.Int64N(hi-lo+1) }
func (r *Rand) chance(p float64) bool      { return r.Float64() < p }
func pick[T any](r *Rand, xs []T) T        { return xs[r.IntN(len(xs))] }

func (r *Rand) subset(xs []string) []string {
	var out []string
	for _, x := range xs {
		if r.chance(0.4) {
			out = append(out, x)
		}
	}
	return out
}

// GenCart draws one to six lines. Small unit prices keep remainder ties frequent.
func GenCart(r *Rand) Cart {
	c := Cart{Currency: "USD"}
	if r.chance(0.15) {
		c.Currency = "EUR"
	}
	n := int(r.between(1, 6))
	for i := range n {
		unit := r.between(1, 50000)
		if r.chance(0.3) {
			unit = r.between(1, 9)
		}
		c.Lines = append(c.Lines, Line{
			Index:       i,
			ProductID:   r.between(1, 4),
			VariantID:   int64(1000 + i),
			Vendor:      pick(r, vendors),
			ProductTags: r.subset(productTags),
			Quantity:    r.between(1, 12),
			UnitMinor:   unit,
			TaxRateBP:   pick(r, taxRates),
		})
	}
	return c
}

// GenCustomer draws a customer with a random tag set.
func GenCustomer(r *Rand) Customer {
	return Customer{ID: r.between(1, 1_000_000), Tags: r.subset(customerTags)}
}

// RuleShape constrains which combination policies GenRule may draw.
type RuleShape struct {
	// Plain forces combinable rules outside any exclusive group.
	Plain bool
	// Group forces combinable rules inside this exclusive group.
	Group string
}

// GenRule draws one rule against the cart's variants. IDs are chosen by the caller.
func GenRule(r *Rand, c Cart, id int64, shape RuleShape) Rule {
	rule := Rule{ID: id, Priority: int(r.between(-2, 3)), Combinable: true}
	switch {
	case shape.Group != "":
		rule.ExclusiveGroup = shape.Group
	case shape.Plain:
	default:
		if r.chance(0.3) {
			rule.ExclusiveGroup = pick(r, groups)
		}
		if r.chance(0.15) {
			rule.Combinable = false
		}
	}
	if r.chance(0.6) {
		rule.Action = Action{Kind: PercentOff, PercentBP: pick(r, percents)}
	} else {
		rule.Action = Action{Kind: FixedOff, AmountMinor: r.between(1, 40000)}
	}
	if r.chance(0.3) {
		rule.CapMinor = r.between(1, 20000)
	}
	if r.chance(0.1) {
		rule.Currency = pick(r, []string{"USD", "EUR"})
	}
	switch r.IntN(5) {
	case 0:
		rule.Target.ProductTag = pick(r, productTags)
	case 1:
		rule.Target.Vendor = pick(r, vendors)
	case 2:
		for _, l := range c.Lines {
			if r.chance(0.5) {
				rule.Target.VariantIDs = append(rule.Target.VariantIDs, l.VariantID)
			}
		}
	}
	if r.chance(0.3) {
		rule.Customer = CustomerCondition{Mode: pick(r, []TagMatch{TagAny, TagAll, TagNone}), Tags: r.subset(customerTags)}
		if len(rule.Customer.Tags) == 0 {
			rule.Customer.Tags = []string{pick(r, customerTags)}
		}
	}
	return rule
}

// ruleIDs draws n distinct rule IDs; their order is not their priority.
func ruleIDs(r *Rand, n int) []int64 {
	ids := map[int64]bool{}
	out := make([]int64, 0, n)
	for len(out) < n {
		id := r.between(1, 999)
		if !ids[id] {
			ids[id] = true
			out = append(out, id)
		}
	}
	return out
}

// GenInput draws a cart, a customer and zero to six rules of any combination policy.
func GenInput(r *Rand) Input {
	return genInput(r, 0, 6, RuleShape{})
}

// GenGroupInput draws rules that all sit in one exclusive group.
func GenGroupInput(r *Rand) Input {
	return genInput(r, 2, 5, RuleShape{Group: "g1"})
}

// GenSingleRuleInput draws exactly one rule.
func GenSingleRuleInput(r *Rand) Input {
	return genInput(r, 1, 1, RuleShape{})
}

func genInput(r *Rand, lo, hi int64, shape RuleShape) Input {
	in := Input{Cart: GenCart(r), Customer: GenCustomer(r)}
	for _, id := range ruleIDs(r, int(r.between(lo, hi))) {
		in.Rules = append(in.Rules, GenRule(r, in.Cart, id, shape))
	}
	// Guarantee at least one plain combinable rule sometimes, so property ① has a domain.
	if shape == (RuleShape{}) && len(in.Rules) > 0 && r.chance(0.5) {
		in.Rules[0].ExclusiveGroup, in.Rules[0].Combinable = "", true
	}
	return in
}

// GenRefundSteps draws partial refunds that never exceed a line's quantity; with full set,
// the steps end with every unit of every line refunded.
func GenRefundSteps(r *Rand, c Cart, full bool) []RefundStep {
	left := make([]int64, len(c.Lines))
	for i, l := range c.Lines {
		left[i] = l.Quantity
	}
	var steps []RefundStep
	for {
		open := slices.IndexFunc(left, func(q int64) bool { return q > 0 })
		if open < 0 || (!full && r.chance(0.2)) {
			return steps
		}
		i := r.IntN(len(left))
		if left[i] == 0 {
			i = open
		}
		q := r.between(1, left[i])
		left[i] -= q
		steps = append(steps, RefundStep{Line: i, Quantity: q})
	}
}

// Clone deep-copies an input so checkers can mutate it.
func (in Input) Clone() Input {
	out := Input{Cart: Cart{Currency: in.Cart.Currency}, Customer: Customer{ID: in.Customer.ID, Tags: slices.Clone(in.Customer.Tags)}}
	for _, l := range in.Cart.Lines {
		l.ProductTags = slices.Clone(l.ProductTags)
		out.Cart.Lines = append(out.Cart.Lines, l)
	}
	for _, rule := range in.Rules {
		rule.Target.VariantIDs = slices.Clone(rule.Target.VariantIDs)
		rule.Customer.Tags = slices.Clone(rule.Customer.Tags)
		out.Rules = append(out.Rules, rule)
	}
	return out
}
