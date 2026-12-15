package pricing

import "testing"

func TestUnitIsOccupiedByAtMostOneAction(t *testing.T) {
	bundle := CartAction{Kind: "bundle", Components: []BundleComponent{{1, 2}}, AmountMinor: 120}
	buy := CartAction{Kind: "buy_get", Buy: 1, Get: 1, BasisPoints: 10000}
	for _, prio := range []int32{0, 2} {
		buy.Priority = prio
		q := quoteActions(t, actionCart(3), bundle, buy)
		want := int64(1)
		if prio > 0 {
			want = 2
		}
		if len(q.Allocations) != 1 || q.Allocations[0].RuleID != want {
			t.Fatal(q)
		}
	}
}
