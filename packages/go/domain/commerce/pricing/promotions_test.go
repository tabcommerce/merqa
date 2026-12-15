package pricing

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProgressMatchesRequote(t *testing.T) {
	start := time.Date(2026, 12, 6, 14, 30, 0, 0, time.UTC)
	end := start.Add(59 * time.Second)
	r := PromotionRule{PromotionCandidate: PromotionCandidate{ID: 9, Method: "automatic", Priority: 3, Combinations: []string{}, Currency: "USD"}, Title: "Save", Kind: "fixed_cart", Basis: "subtotal", Steps: []PromotionStep{{100, 13}, {200, 37}}, Markets: []string{"us"}, StartsAt: &start, EndsAt: &end}
	c := PromotionCart{Currency: "USD", MarketPath: []string{"us"}, IssuedAt: end, Lines: []PromotionLine{{Product: 1, Quantity: 1}}}
	for _, n := range []int64{99, 100, 199, 200, 100, 99} {
		c.Lines[0].UnitMinor = n
		c.Lines[0].DisplaySubtotal = n
		got, err := QuotePromotions(c, []PromotionRule{r})
		if err != nil {
			t.Fatal(err)
		}
		want, remain, next := int64(0), 100-n, int64(13)
		if n >= 100 {
			want, remain, next = 13, 200-n, 37
		}
		if n >= 200 {
			want, remain = 37, 0
		}
		if want == 0 && len(got.Applied) != 0 || want > 0 && (len(got.Applied) != 1 || !slices.Equal(got.Applied[0].LineMinor, []int64{want})) {
			t.Fatalf("at %d applied %+v", n, got.Applied)
		}
		if remain == 0 {
			if len(got.Progress) != 0 {
				t.Fatal("hint at last tier")
			}
		} else if len(got.Progress) != 1 || got.Progress[0].Remaining != remain || got.Progress[0].BenefitMinor != next {
			t.Fatalf("at %d hints %+v", n, got.Progress)
		}
	}
	for _, alter := range []func(*PromotionCart){func(c *PromotionCart) { c.IssuedAt = c.IssuedAt.Add(time.Second) }, func(c *PromotionCart) { c.MarketPath = []string{"ca"} }} {
		other := c
		alter(&other)
		got, err := QuotePromotions(other, []PromotionRule{r})
		if err != nil || len(got.Progress)+len(got.Applied) != 0 {
			t.Fatalf("inactive %v %v", got, err)
		}
	}
	code := r
	code.ID = 2
	code.Method = "code"
	code.Title = "PRIVATE-SCOPE"
	code.Code = "private-coupon"
	code.Steps = nil
	code.Amount = 1
	for _, entered := range [][]string{nil, {code.Code}} {
		c.Codes = entered
		got, err := QuotePromotions(c, []PromotionRule{r, code})
		if err != nil {
			t.Fatal(err)
		}
		if len(entered) > 0 && (len(got.Applied) != 1 || got.Applied[0].ID != 2 || len(got.Progress) != 0) {
			t.Fatalf("losing automatic promised: %+v", got)
		}
		b, _ := json.Marshal(got.Progress)
		if strings.Contains(strings.ToLower(string(b)), "private") {
			t.Fatal("private coupon disclosed")
		}
	}
}

func TestExcludedPaidCollectionDisqualifiesCartButNotGift(t *testing.T) {
	c := PromotionCart{Currency: "USD", IssuedAt: time.Now(), Lines: []PromotionLine{{Product: 1, Quantity: 1, UnitMinor: 100, Collections: []int64{}}, {Product: 2, Quantity: 1, UnitMinor: 99, Collections: []int64{7}}}, Gifts: map[int64]PromotionGiftStock{9: {UnitMinor: 20, Available: 1}}}
	r := PromotionRule{PromotionCandidate: PromotionCandidate{ID: 1, Currency: "USD", Method: "automatic", Combinations: []string{}}, Amount: 10, ExcludedCollections: []int64{7}, GiftProduct: 9, GiftQuantity: 1}
	for _, kind := range []string{"fixed_cart", "free_shipping", "free_gift"} {
		r.Kind = kind
		q, err := QuotePromotions(c, []PromotionRule{r})
		if err != nil || (len(q.Applied) == 1) != (kind == "free_gift") {
			t.Fatalf("%s with excluded paid item: %+v %v", kind, q, err)
		}
	}
	c.Lines[1].Gift = true
	r.Kind = "fixed_cart"
	q, err := QuotePromotions(c, []PromotionRule{r})
	if err != nil || len(q.Applied) != 1 || !slices.Equal(q.Applied[0].LineMinor, []int64{10, 0}) {
		t.Fatalf("excluded free item: %+v %v", q, err)
	}
}

func TestBuyGetReservesOverlappingBuyUnits(t *testing.T) {
	r := PromotionRule{PromotionCandidate: PromotionCandidate{ID: 1, Currency: "USD", Method: "automatic", Combinations: []string{}}, Kind: "buy_x_get_y", Products: []int64{11}, BuyGet: &PromotionBuyGet{Buy: 2, Get: 2, Percent: 50, Products: []int64{11, 12, 13}}}
	c := PromotionCart{Currency: "USD", IssuedAt: time.Now(), Lines: []PromotionLine{{Product: 11, Quantity: 3, UnitMinor: 61}, {Product: 12, Quantity: 1, UnitMinor: 65}, {Product: 13, Quantity: 1, UnitMinor: 71}}}
	q, err := QuotePromotions(c, []PromotionRule{r})
	if err != nil || len(q.Applied) != 1 || !slices.Equal(q.Applied[0].LineMinor, []int64{31, 32, 0}) {
		t.Fatalf("overlapping buy/get or cent tie: %+v %v", q, err)
	}
}

func TestPrivateHintsForCompatibleTiersAreBounded(t *testing.T) {
	c := PromotionCart{Currency: "USD", IssuedAt: time.Now(), Lines: []PromotionLine{{Product: 1, Quantity: 1, UnitMinor: 100, DisplaySubtotal: 100}}}
	rules := []PromotionRule{}
	for i := int64(1); i <= 4; i++ {
		rules = append(rules, PromotionRule{PromotionCandidate: PromotionCandidate{ID: i, Currency: "USD", Method: "automatic", Combinations: []string{"order"}}, Kind: "fixed_cart", Basis: "subtotal", Title: "Private offer", Steps: []PromotionStep{{101, i}}})
	}
	q, err := QuotePromotions(c, rules)
	if err != nil || len(q.Progress) != 3 || q.Progress[0].BenefitMinor != 4 {
		t.Fatalf("compatible offers: %+v %v", q, err)
	}
	c.Lines[0].UnitMinor++
	c.Lines[0].DisplaySubtotal++
	q, err = QuotePromotions(c, rules)
	if err != nil || len(q.Applied) != 4 || len(q.Progress) != 0 {
		t.Fatalf("at target: %+v %v", q, err)
	}
}

func TestDeclinedGiftAndFinalCustomer(t *testing.T) {
	c := PromotionCart{Currency: "USD", IssuedAt: time.Now(), Lines: []PromotionLine{{Product: 1, Quantity: 3, UnitMinor: 100}}, FirstOrder: new(true), Gifts: map[int64]PromotionGiftStock{77: {UnitMinor: 55, Available: 1}}}
	r := PromotionRule{PromotionCandidate: PromotionCandidate{ID: 7, Currency: "USD", Method: "automatic", Combinations: []string{}}, Kind: "free_gift", MinimumQuantity: 3, FirstOrder: true, GiftProduct: 77, GiftQuantity: 1}
	for _, tc := range []struct {
		qty                            int64
		declined, first, grant, retain bool
	}{{3, false, true, true, false}, {3, true, true, false, true}, {2, true, true, false, false}, {3, false, false, false, false}} {
		c.Lines[0].Quantity = tc.qty
		c.DeclinedGifts = map[int64]bool{7: tc.declined}
		c.FirstOrder = &tc.first
		q, err := QuotePromotions(c, []PromotionRule{r})
		if err != nil || (len(q.Applied) > 0) != tc.grant || slices.Contains(q.DeclinedGifts, int64(7)) != tc.retain {
			t.Fatalf("%+v => %+v %v", tc, q, err)
		}
		if tc.grant && (q.Applied[0].GiftProduct != 77 || q.Applied[0].GiftQuantity != 1 || q.Applied[0].BenefitMinor != 55 || q.Applied[0].LineMinor[0] != 0) {
			t.Fatalf("gift deducted from paid row: %+v", q)
		}
	}
}

func TestCompatibleGiftsCannotPromiseTheSameAvailableUnitsTwice(t *testing.T) {
	r := PromotionRule{PromotionCandidate: PromotionCandidate{ID: 1, Currency: "USD", Method: "automatic", Combinations: []string{"product"}}, Kind: "free_gift", GiftProduct: 77, GiftQuantity: 2}
	r2 := r
	r2.ID, r2.GiftQuantity = 2, 1
	c := PromotionCart{Currency: "USD", IssuedAt: time.Now(), Lines: []PromotionLine{{Product: 1, Quantity: 1, UnitMinor: 100}}, Gifts: map[int64]PromotionGiftStock{77: {UnitMinor: 9, Available: 2}}, DeclinedGifts: map[int64]bool{}}
	if q, err := QuotePromotions(c, []PromotionRule{r, r2}); err == nil || len(q.Applied) != 0 {
		t.Fatalf("promised three from two remaining units: %+v %v", q, err)
	}
	c.Gifts[77] = PromotionGiftStock{UnitMinor: 9, Available: 3}
	if q, err := QuotePromotions(c, []PromotionRule{r, r2}); err != nil || len(q.Applied) != 2 {
		t.Fatalf("three available: %+v %v", q, err)
	}
}
