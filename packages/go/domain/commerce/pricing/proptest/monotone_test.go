package proptest

import "testing"

// CASE-D8-PROP-MONOTONE: dropping a combinable rule outside any exclusive group never lowers
// the payable total beyond the rounding slack. The domain excludes grouped and non-combinable
// rules (lane index §5); the slack is explained on Monotone. Choosing the "best" option by
// discount amount instead of payable total breaks the property once lines carry different tax
// rates, so that fault is listed too.
func TestRemovingCombinableRuleNeverLowersTotal(t *testing.T) {
	gate(t, GenInput, Monotone, faultLastWins, faultBestByDiscount)
}

// The smallest input where floor-then-split rounding makes the strict form of property ① false.
// Line A (24) and line B (6), no tax. Rule 999 takes 100% of A first; rule 448's 10% of what is
// left (6) floors to 0; fixed rule 31 finds A empty. Without rule 999, rule 448 takes 3 of 30
// (largest remainder gives B the odd unit) and rule 31 still empties A: the customer pays 5, not 6.
// Any engine faithful to §5 behaves this way, so the property carries a slack.
func TestMonotoneRoundingSlackIsReal(t *testing.T) {
	in := Input{
		Cart: Cart{Currency: "USD", Lines: []Line{
			{Index: 0, VariantID: 1000, Vendor: "acme", Quantity: 1, UnitMinor: 24},
			{Index: 1, VariantID: 1001, Vendor: "globex", Quantity: 6, UnitMinor: 1},
		}},
		Rules: []Rule{
			{ID: 448, Priority: 1, Combinable: true, Action: Action{Kind: PercentOff, PercentBP: 1000}},
			{ID: 999, Priority: 3, Combinable: true, Action: Action{Kind: PercentOff, PercentBP: 10000}, Target: Target{Vendor: "acme"}},
			{ID: 31, Combinable: true, Action: Action{Kind: FixedOff, AmountMinor: 30}, Target: Target{VariantIDs: []int64{1000}}},
		},
	}
	t.Run("reference", func(t *testing.T) {
		e := Reference()
		with, err := e.Quote(in)
		if err != nil {
			t.Fatal(err)
		}
		less := in.Clone()
		less.Rules = []Rule{less.Rules[0], less.Rules[2]}
		without, err := e.Quote(less)
		if err != nil {
			t.Fatal(err)
		}
		if with.Total != 6 || without.Total != 5 {
			t.Fatalf("totals with/without rule 999 = %d/%d, want 6/5 under floor-then-split rounding", with.Total, without.Total)
		}
		if err := Monotone(e)(in, nil); err != nil {
			t.Fatalf("a one-unit loss is within the slack: %v", err)
		}
	})
	// The 6/5 totals need line-scoped targets; an engine whose conditions gate the whole cart
	// (D1) prices this input differently, so only the property itself is asserted on it.
	t.Run("engine", func(t *testing.T) {
		if err := Monotone(engineUnderTest(t))(in, nil); err != nil {
			t.Fatal(err)
		}
	})
}
