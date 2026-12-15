package pricing

import (
	"slices"
	"testing"
	"time"
)

func TestVolumeDiscountQualifiesAcrossPaidProducts(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	r := PromotionRule{PromotionCandidate: PromotionCandidate{ID: 18, Method: "automatic", Currency: "USD", Combinations: []string{}}, Kind: "percent", Amount: 125000, Products: []int64{12, 19}, MinimumQuantity: 3}
	c := PromotionCart{Currency: "USD", IssuedAt: start, Lines: []PromotionLine{{Product: 12, Quantity: 1, UnitMinor: 80}, {Product: 19, Quantity: 2, UnitMinor: 100}, {Product: 2, Quantity: 1, UnitMinor: 500}}}
	q, err := QuotePromotions(c, []PromotionRule{r})
	if err != nil || len(q.Applied) != 1 || !slices.Equal(q.Applied[0].LineMinor, []int64{10, 25, 0}) {
		t.Fatalf("volume campaign: %+v %v", q, err)
	}
	c.Lines[1].Gift = true
	q, err = QuotePromotions(c, []PromotionRule{r})
	if err != nil || len(q.Applied) != 0 {
		t.Fatalf("gift qualified: %+v %v", q, err)
	}
}

func TestPromotionDebitsUseNativeTaxBasis(t *testing.T) {
	c := NativeCart{MarketDecimals: new(2), Inclusive: true, Lines: []NativeLine{{UnitMinor: 12600, Quantity: 1, Rates: []NativeRate{{1, 50000, false}, {2, 200000, true}}}}}
	q := PromotionQuote{Applied: []PromotionOffer{{PromotionCandidate: PromotionCandidate{ID: 7}, LineMinor: []int64{126}}}}
	amounts, net, err := PriceNativeAfterPromotions(c, q)
	if err != nil || amounts.Total != 12474 || amounts.LineNet[0] != 9900 || net[7] != 100 {
		t.Fatalf("native tax/platform rule net: %+v %v %v", amounts, net, err)
	}
}
