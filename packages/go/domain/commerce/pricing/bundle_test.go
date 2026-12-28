package pricing

import "testing"

func TestBundleFixedPriceAcrossSets(t *testing.T) {
	a := CartAction{Kind: "bundle", Components: []BundleComponent{{1, 1}, {2, 2}}, AmountMinor: 201}
	for _, tc := range []struct{ x, y, cut int64 }{{1, 1, 0}, {1, 2, 99}, {3, 5, 198}} {
		q := quoteActions(t, actionCart(tc.x, tc.y), a)
		if tc.cut == 0 {
			if len(q.Allocations) != 0 {
				t.Fatal(q)
			}
			continue
		}
		if len(q.Allocations) != 1 || q.Allocations[0].LineMinor[0] != tc.cut/3 || q.Allocations[0].LineMinor[1] != tc.cut*2/3 {
			t.Fatal(q)
		}
	}
}

func TestBundleMatchesOnlyTheSelectedSellableItem(t *testing.T) {
	cart := DiscountSnapshot{Currency: "USD", Lines: []DiscountLine{
		{ProductID: 1, Variant: 2, Quantity: 1, BaseMinor: 3800},
		{ProductID: 3, Quantity: 1, BaseMinor: 4400},
	}}
	for _, id := range []int64{1, 2, 4} {
		q := quoteActions(t, cart, CartAction{Kind: "bundle", Components: []BundleComponent{{id, 1}, {3, 1}}, AmountMinor: 6900})
		if (len(q.Allocations) == 1) != (id == 2) {
			t.Fatalf("component %d: %+v", id, q)
		}
	}
}
