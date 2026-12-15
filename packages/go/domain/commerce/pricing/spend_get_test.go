package pricing

import "testing"

func TestSpendThresholdUnlocksReward(t *testing.T) {
	a := CartAction{Kind: "spend_get", Threshold: 200, Basis: "before", AmountMinor: 20}
	b := a
	b.Basis = "after"
	q := quoteActions(t, actionCart(2), a, b, a)
	if len(q.Allocations) != 2 || q.Allocations[1].RuleID != 3 || q.Allocations[1].saving() != 20 {
		t.Fatal(q)
	}
	a.AmountMinor = 0
	a.GiftVariant = 9
	a.Get = 1
	q = quoteActions(t, actionCart(2), a)
	if len(q.Cart.Lines) != 2 || q.Cart.Lines[1].Variant != 9 || q.Allocations[0].LineMinor[1] != 70 {
		t.Fatal(q)
	}
}
