package proptest

import (
	"encoding/json"
	"fmt"
	"strconv"

	"tabcommerce.io/domain/commerce/pricing"
)

// d1Engine prices a proptest input with the D1 engine: pricing.QuoteDiscounts selects, combines,
// caps and allocates, and pricing.PriceNativeAfterPromotions taxes the discounted lines (exclusive
// tax, two decimals, per-line rounding).
//
// D1 conditions gate a rule for the whole cart and its action spreads over every line, so a
// proptest Target becomes an eligibility condition ("the cart has a line from this vendor / with
// this tag / of these variants") rather than a line scope. The checkers only read the engine's own
// output, so this mapping changes which carts a rule fires on, not what the properties demand.
type d1Engine struct{}

func d1Condition(kind, mode string, values ...string) map[string]any {
	return map[string]any{"kind": kind, "mode": mode, "values": values}
}

func d1Rule(r Rule) (pricing.DiscountRule, error) {
	var children []map[string]any
	if r.Customer.Mode != "" {
		children = append(children, d1Condition("customer_tag", string(r.Customer.Mode), r.Customer.Tags...))
	}
	if r.Currency != "" {
		children = append(children, d1Condition("currency", "any", r.Currency))
	}
	if r.Target.Vendor != "" {
		children = append(children, d1Condition("vendor", "any", r.Target.Vendor))
	}
	if r.Target.ProductTag != "" {
		children = append(children, d1Condition("product_tag", "any", r.Target.ProductTag))
	}
	if len(r.Target.VariantIDs) > 0 {
		ids := make([]string, len(r.Target.VariantIDs))
		for i, id := range r.Target.VariantIDs {
			ids[i] = strconv.FormatInt(id, 10)
		}
		children = append(children, d1Condition("variant", "any", ids...))
	}
	action := map[string]any{"kind": string(r.Action.Kind)}
	switch r.Action.Kind {
	case PercentOff:
		action["basis_points"] = r.Action.PercentBP
	case FixedOff:
		action["amount_minor"] = r.Action.AmountMinor
	}
	def := map[string]any{"version": pricing.DefinitionVersion, "action": action}
	if len(children) > 0 {
		def["condition"] = map[string]any{"kind": "all", "children": children}
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return pricing.DiscountRule{}, err
	}
	compiled, err := pricing.CompileDefinition(raw)
	if err != nil {
		return pricing.DiscountRule{}, fmt.Errorf("rule %d definition %s: %w", r.ID, raw, err)
	}
	return pricing.DiscountRule{
		ID: r.ID, Revision: 1, Priority: int32(r.Priority), ExclusiveGroup: r.ExclusiveGroup,
		Combinable: r.Combinable, CapMinor: r.CapMinor, Method: "automatic", Definition: compiled,
	}, nil
}

func (d1Engine) Quote(in Input) (Result, error) {
	snap := pricing.DiscountSnapshot{Currency: in.Cart.Currency, CustomerTags: append([]string{}, in.Customer.Tags...)}
	native := pricing.NativeCart{MarketDecimals: new(int)}
	*native.MarketDecimals = 2
	for _, l := range in.Cart.Lines {
		snap.Lines = append(snap.Lines, pricing.DiscountLine{
			BaseMinor: l.Base(), Quantity: l.Quantity, Variant: l.VariantID,
			ProductTags: append([]string{}, l.ProductTags...), Vendor: l.Vendor,
		})
		var rates []pricing.NativeRate
		if l.TaxRateBP > 0 {
			rates = []pricing.NativeRate{{ID: l.TaxRateBP, PercentE4: l.TaxRateBP * 100}} // one rate ID per rate
		}
		native.Lines = append(native.Lines, pricing.NativeLine{UnitMinor: l.UnitMinor, Quantity: l.Quantity, Rates: rates})
	}
	rules := make([]pricing.DiscountRule, 0, len(in.Rules))
	for _, r := range in.Rules {
		dr, err := d1Rule(r)
		if err != nil {
			return Result{}, err
		}
		rules = append(rules, dr)
	}
	allocs, err := pricing.QuoteDiscountsByPayable(snap, rules, func(trial []pricing.DiscountAllocation) (int64, error) {
		taxed, _, err := pricing.PriceNativeAfterPromotions(native, pricing.AllocatedPromotions(trial))
		return taxed.Total, err
	})
	if err != nil {
		return Result{}, err
	}
	n := len(in.Cart.Lines)
	left := make([]int64, n)
	for i, l := range in.Cart.Lines {
		left[i] = l.Base()
	}
	res := Result{Lines: make([]LineResult, n)}
	var quote pricing.PromotionQuote
	for _, a := range allocs {
		applied := Applied{RuleID: a.RuleID, Bases: append([]int64{}, left...), Allocation: append([]int64{}, a.LineMinor...)}
		for i, x := range a.LineMinor {
			applied.Amount += x
			left[i] -= x
		}
		if applied.Amount == 0 {
			continue
		}
		res.Applied = append(res.Applied, applied)
		quote.Applied = append(quote.Applied, pricing.PromotionOffer{PromotionCandidate: pricing.PromotionCandidate{ID: a.RuleID}, LineMinor: a.LineMinor})
	}
	taxed, _, err := pricing.PriceNativeAfterPromotions(native, quote)
	if err != nil {
		return Result{}, fmt.Errorf("tax: %w", err)
	}
	const micro = 1_000_000
	roundMicro := func(x int64) int64 { return (x + micro/2) / micro } // half up, as native exclusive tax
	for i, l := range in.Cart.Lines {
		lr := LineResult{Base: l.Base(), Net: left[i]}
		lr.Discount = lr.Base - lr.Net
		for _, rate := range taxed.Lines[i].Rates {
			lr.TaxBefore += roundMicro(rate.Subtotal)
			lr.Tax += roundMicro(rate.Total)
		}
		res.Lines[i] = lr
		res.Subtotal += lr.Base
		res.Discount += lr.Discount
		res.Tax += lr.Tax
	}
	res.Total = res.Subtotal - res.Discount + res.Tax
	return res, nil
}
