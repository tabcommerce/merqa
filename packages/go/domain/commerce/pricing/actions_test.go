package pricing

import "testing"

func actionCart(q ...int64) DiscountSnapshot {
	c := DiscountSnapshot{Currency: "USD", ShippingMinor: 80}
	for i, n := range q {
		c.Lines = append(c.Lines, DiscountLine{Variant: int64(i + 1), Quantity: n, BaseMinor: 100 * n})
	}
	return c
}
func quoteActions(t *testing.T, c DiscountSnapshot, actions ...CartAction) ActionQuote {
	t.Helper()
	for i := range actions {
		actions[i].ID = int64(i + 1)
	}
	q, err := QuoteCartActions(c, ActionFacts{Zone: "us", Method: "ground", Gifts: map[int64]PromotionGiftStock{9: {UnitMinor: 70, Available: 3}}}, actions)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestCapsBoundSavingsAndKeepGiftsFullyDiscounted(t *testing.T) {
	q := quoteActions(t, actionCart(4),
		CartAction{Kind: "gift_loop", Buy: 1, Get: 1, GiftVariant: 9, CapMinor: 145},
		CartAction{Kind: "bundle", Components: []BundleComponent{{1, 2}}, AmountMinor: 1, CapMinor: 99})
	if len(q.Allocations) != 2 || q.Cart.Lines[1].Quantity != 2 || q.Allocations[0].LineMinor[1] != 140 || q.Allocations[1].LineMinor[0] != 99 || q.Shortfalls[1] != 0 {
		t.Fatal(q)
	}
}
