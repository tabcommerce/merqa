package pricing

import (
	"slices"
	"testing"
)

func fixedRule(id, amount int64) DiscountRule {
	return DiscountRule{ID: id, Combinable: true, Definition: CompiledDefinition{Definition{Version: 1, Action: Action{Kind: "fixed", AmountMinor: amount}}}}
}
func checkQuote(t *testing.T, rules ...DiscountRule) []DiscountAllocation {
	t.Helper()
	got, err := QuoteDiscounts(DiscountSnapshot{Currency: "USD", Lines: []DiscountLine{{Quantity: 2, BaseMinor: 5}, {Quantity: 1, BaseMinor: 5}}}, rules)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
func TestCapLimitsRuleTotal(t *testing.T) {
	r := fixedRule(1, 10)
	r.CapMinor = 3
	q := checkQuote(t, r)
	if len(q) != 1 || !slices.Equal(q[0].LineMinor, []int64{2, 1}) {
		t.Fatal(q)
	}
}
func TestExclusiveGroupPicksBestSingleRule(t *testing.T) {
	a, b := fixedRule(1, 2), fixedRule(2, 6)
	a.ExclusiveGroup = "g"
	b.ExclusiveGroup = "g"
	q := checkQuote(t, a, b)
	if len(q) != 1 || q[0].RuleID != 2 {
		t.Fatal(q)
	}
}
func TestNonCombinableRuleStandsAlone(t *testing.T) {
	a, b, c := fixedRule(1, 8), fixedRule(2, 3), fixedRule(3, 4)
	a.Combinable = false
	q := checkQuote(t, c, a, b)
	if len(q) != 1 || q[0].RuleID != 1 {
		t.Fatal(q)
	}
}

func TestDiscountShippingAndFullWidthPercentage(t *testing.T) {
	cart := DiscountSnapshot{Currency: "USD", ShippingMinor: 5, Lines: []DiscountLine{{BaseMinor: 1 << 62, Quantity: 1}}}
	percent := fixedRule(1, 1)
	percent.Definition.definition.Action = Action{Kind: "percent", BasisPoints: 7500}
	ship := fixedRule(2, 1)
	ship.Definition.definition.Action = Action{Kind: "free_shipping"}
	other := ship
	other.ID = 3
	allocations, err := QuoteDiscounts(cart, []DiscountRule{other, ship, percent})
	if err != nil || len(allocations) != 2 || allocations[0].LineMinor[0] != 3*(1<<60) || allocations[1].ShippingMinor != 5 {
		t.Fatalf("%v %v", allocations, err)
	}
}

// A fixed-per-item rule saves 60 plus 50 tax; the nominally larger fixed
// discount saves 64 plus 32 tax. The five taxable units are on the first line.
func TestExclusiveGroupMinimizesPayable(t *testing.T) {
	cart := DiscountSnapshot{Currency: "USD", Lines: []DiscountLine{{BaseMinor: 100, Quantity: 5}, {BaseMinor: 100, Quantity: 1}}}
	native := NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{UnitMinor: 20, Quantity: 5, Rates: []NativeRate{{ID: 1, PercentE4: 1000000}}}, {UnitMinor: 100, Quantity: 1}}}
	perItem, fixed := fixedRule(10, 10), fixedRule(20, 64)
	perItem.Definition.definition.Action.Kind = "fixed_per_item"
	perItem.ExclusiveGroup = "offer"
	fixed.ExclusiveGroup = "offer"
	fixed.Priority = 2
	for _, rules := range [][]DiscountRule{{fixed, perItem}, {perItem, fixed}} {
		for _, tc := range []struct{ amount, winner int64 }{{64, 10}, {73, 20}, {80, 20}} {
			for i := range rules {
				if rules[i].ID == 20 {
					rules[i].Definition.definition.Action.AmountMinor = tc.amount
				}
			}
			got, err := QuoteDiscountsByPayable(cart, rules, func(allocations []DiscountAllocation) (int64, error) {
				amounts, _, err := PriceNativeAfterPromotions(native, AllocatedPromotions(allocations))
				return amounts.Total, err
			})
			if err != nil || len(got) != 1 || got[0].RuleID != tc.winner {
				t.Fatalf("fixed amount %d: want rule %d, got %+v (%v)", tc.amount, tc.winner, got, err)
			}
		}
	}
}
