package pricing

import "testing"

func TestTieredUnitPriceAtBoundaries(t *testing.T) {
	a := CartAction{Kind: "tiered", Steps: []PromotionStep{{2, 90}, {4, 75}}}
	for _, tc := range []struct{ n, cut int64 }{{1, 20}, {2, 30}, {3, 100}, {4, 125}} {
		q := quoteActions(t, actionCart(1, tc.n), a)
		if len(q.Allocations) != 1 || q.Allocations[0].saving() != tc.cut {
			t.Fatal(q)
		}
	}
}
