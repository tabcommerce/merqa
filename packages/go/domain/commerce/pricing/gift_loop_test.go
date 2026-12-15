package pricing

import "testing"

func TestGiftLoopRepeatsUpToLimit(t *testing.T) {
	a := CartAction{Kind: "gift_loop", Buy: 2, Get: 2, MaxUses: 2, GiftVariant: 9}
	for _, tc := range []struct{ n, gift, missing int64 }{{1, 0, 0}, {2, 2, 0}, {6, 3, 1}} {
		q := quoteActions(t, actionCart(tc.n), a)
		if tc.gift == 0 {
			if len(q.Cart.Lines) != 1 {
				t.Fatal(q)
			}
			continue
		}
		l := q.Cart.Lines[1]
		if l.Variant != 9 || l.Quantity != tc.gift || q.Allocations[0].LineMinor[1] != l.BaseMinor || q.Shortfalls[1] != tc.missing {
			t.Fatal(q)
		}
	}
}

func TestGiftVariantsShareStockOnlyWithinEachCandidate(t *testing.T) {
	cart := DiscountSnapshot{Currency: "USD", Lines: []DiscountLine{{BaseMinor: 400, Quantity: 4}}}
	facts := ActionFacts{Gifts: map[int64]PromotionGiftStock{10: {UnitMinor: 3, Available: 3}, 11: {UnitMinor: 9, Available: 3}}, GiftOwners: map[int64]int64{10: 99, 11: 99}}
	actions := []CartAction{{ID: 1, Kind: "gift_loop", Priority: 9, Buy: 1, Get: 1, MaxUses: 2, GiftVariant: 10}, {ID: 2, Kind: "gift_loop", Buy: 1, Get: 1, GiftVariant: 11}}
	for range 2 {
		q, err := QuoteCartActions(cart, facts, actions)
		if err != nil || len(q.GiftLines) != 2 || q.Cart.Lines[q.GiftLines[1]].Quantity != 2 || q.Cart.Lines[q.GiftLines[2]].Quantity != 1 || q.Shortfalls[2] != 1 {
			t.Fatal(q, err)
		}
	}
}
