// Package proptest is the discount property gate (plan 2026-12-10-s4-d8-discount-acceptance).
//
// It holds engine-neutral inputs and results, a seeded generator, a shrinker, the nine property
// checkers, and a reference model. The checkers judge one engine's outputs on their own (invariants
// and metamorphic relations); they never compare an engine to the reference model. The reference
// model and its fault knobs exist so the gate proves itself: the reference satisfies every
// property, and each fault breaks the property it targets. Implementing lanes are bound through
// the Engine, Allocator and Refunder ports in this package's tests.
package proptest

// Line is one cart line. Index is its position in the cart and the remainder tie-break key.
type Line struct {
	Index       int      `json:"index"`
	ProductID   int64    `json:"product_id"`
	VariantID   int64    `json:"variant_id"`
	Vendor      string   `json:"vendor,omitempty"`
	ProductTags []string `json:"product_tags,omitempty"`
	Quantity    int64    `json:"quantity"`
	UnitMinor   int64    `json:"unit_minor"`
	// TaxRateBP is an exclusive tax rate in basis points (1 = 0.01%).
	TaxRateBP int64 `json:"tax_rate_bp,omitempty"`
}

// Base is the line's discountable base in minor units.
func (l Line) Base() int64 { return l.Quantity * l.UnitMinor }

// Cart is the cart snapshot the engine prices.
type Cart struct {
	Currency string `json:"currency"`
	Lines    []Line `json:"lines"`
}

// Customer is the customer snapshot: only tags take part in eligibility.
type Customer struct {
	ID   int64    `json:"id"`
	Tags []string `json:"tags,omitempty"`
}

// ActionKind names a discount action.
type ActionKind string

const (
	// PercentOff takes PercentBP basis points off the target base.
	PercentOff ActionKind = "percent"
	// FixedOff takes AmountMinor off the target base, never more than the base.
	FixedOff ActionKind = "fixed"
)

// Action is what a rule takes off.
type Action struct {
	Kind        ActionKind `json:"kind"`
	PercentBP   int64      `json:"percent_bp,omitempty"`
	AmountMinor int64      `json:"amount_minor,omitempty"`
}

// TagMatch is the customer-tag condition mode.
type TagMatch string

const (
	TagAny  TagMatch = "any"
	TagAll  TagMatch = "all"
	TagNone TagMatch = "none"
)

// CustomerCondition limits a rule to customers by tag. An empty Mode means every customer.
type CustomerCondition struct {
	Mode TagMatch `json:"mode,omitempty"`
	Tags []string `json:"tags,omitempty"`
}

// Target selects the lines a rule acts on. Empty fields do not narrow; set fields all apply.
type Target struct {
	ProductTag string  `json:"product_tag,omitempty"`
	Vendor     string  `json:"vendor,omitempty"`
	VariantIDs []int64 `json:"variant_ids,omitempty"`
}

// Rule is the engine-neutral discount rule. Higher Priority applies first; ties go to the lower ID.
type Rule struct {
	ID             int64             `json:"id"`
	Priority       int               `json:"priority"`
	ExclusiveGroup string            `json:"exclusive_group,omitempty"`
	Combinable     bool              `json:"combinable"`
	CapMinor       int64             `json:"cap_minor,omitempty"`
	Currency       string            `json:"currency,omitempty"`
	Action         Action            `json:"action"`
	Target         Target            `json:"target"`
	Customer       CustomerCondition `json:"customer"`
}

// Input is one pricing request: the same value goes to cart quote, order quote and simulate.
type Input struct {
	Cart     Cart     `json:"cart"`
	Customer Customer `json:"customer"`
	Rules    []Rule   `json:"rules"`
}

// LineResult is one priced line. Net = Base - Discount; TaxBefore is the tax on Base.
type LineResult struct {
	Base      int64 `json:"base"`
	Discount  int64 `json:"discount"`
	Net       int64 `json:"net"`
	TaxBefore int64 `json:"tax_before"`
	Tax       int64 `json:"tax"`
}

// Applied is one rule that took money off. Bases are the per-line amounts the rule allocated
// over (zero outside its target), Allocation is what each line received, and Amount their sum.
type Applied struct {
	RuleID     int64   `json:"rule_id"`
	Amount     int64   `json:"amount"`
	Bases      []int64 `json:"bases"`
	Allocation []int64 `json:"allocation"`
}

// Result is a priced cart. Total = Subtotal - Discount + Tax.
type Result struct {
	Lines    []LineResult `json:"lines"`
	Applied  []Applied    `json:"applied"`
	Subtotal int64        `json:"subtotal"`
	Discount int64        `json:"discount"`
	Tax      int64        `json:"tax"`
	Total    int64        `json:"total"`
}

// Engine prices one input. Implementations must be deterministic.
type Engine interface {
	Quote(Input) (Result, error)
}

// Allocator splits total over bases by the largest-remainder method.
type Allocator func(total int64, bases []int64) ([]int64, error)

// RefundStep refunds Quantity units of the line at Line.
type RefundStep struct {
	Line     int   `json:"line"`
	Quantity int64 `json:"quantity"`
}

// Refunder returns the amount each successive partial refund gives back for a priced order.
type Refunder interface {
	Refund(cart Cart, priced Result, steps []RefundStep) ([]int64, error)
}

// DiscountRefunder attributes a line's refunded money back to the discounts allocated to it:
// given what the line paid, the money refunded on it so far (cumulative), each rule's allocation
// on the line and what was attributed back before, it returns each rule's cumulative attribution.
// Refunding more than was paid is an error. pricing.RefundDiscounts has this shape.
type DiscountRefunder func(paid, refunded int64, amounts, previous []int64) ([]int64, error)
