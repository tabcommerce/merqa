package discounts

import (
	"testing"
)

func TestPromotionRulesNeedNoAmount(t *testing.T) {
	tiers := &DiscountTiers{Basis: "quantity", Steps: []DiscountTierStep{{Minimum: "2", Amount: "10"}}}
	for _, c := range []struct {
		name  string
		rules *DiscountRules
		want  bool
	}{
		{"no rules", nil, true},
		{"single amount", &DiscountRules{Benefit: "discount"}, true},
		{"tiers", &DiscountRules{Benefit: "discount", Tiers: tiers}, false},
		{"buy x get y", &DiscountRules{Benefit: "buy_x_get_y", BuyXGetY: &DiscountBuyXGetY{BuyQuantity: 2, GetQuantity: 1, Get: "same", Percent: 100}}, false},
		{"free shipping", &DiscountRules{Benefit: "free_shipping"}, false},
	} {
		if got := RequiresAmount(DiscountInput{Rules: c.rules}); got != c.want {
			t.Errorf("%s: requires amount = %v", c.name, got)
		}
	}
}
