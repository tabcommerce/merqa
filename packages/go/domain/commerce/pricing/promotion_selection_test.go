package pricing

import (
	"slices"
	"testing"
)

func TestPromotionSelectionExclusiveAutomatic(t *testing.T) {
	for _, tc := range []struct {
		name     string
		priority int
		benefit  int64
		want     int64
	}{
		{"higher priority beats larger saving", 2, 1, 20},
		{"equal priority prefers larger saving", 1, 101, 20},
		{"equal priority and saving prefer smaller ID", 1, 100, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := PromotionCandidate{ID: 3, Method: "automatic", Eligible: true, Class: "order", Combinations: []string{}, Priority: 1, Currency: "USD", BenefitMinor: 100}
			b := a
			b.ID, b.Priority, b.BenefitMinor = 20, tc.priority, tc.benefit
			for _, offers := range [][]PromotionCandidate{{a, b}, {b, a}} {
				got, err := SelectPromotions("USD", offers)
				if err != nil || !slices.Equal(got, []int64{tc.want}) {
					t.Fatalf("got %v, %v; want [%d]", got, err, tc.want)
				}
			}
		})
	}
}

func TestPromotionSelectionRequiresEveryPairToOptIn(t *testing.T) {
	code := PromotionCandidate{ID: 9, Method: "code", Eligible: true, Currency: "EUR", BenefitMinor: 1, Class: "product", Combinations: []string{"order", "shipping"}}
	order := PromotionCandidate{ID: 2, Method: "automatic", Eligible: true, Currency: "EUR", BenefitMinor: 900, Class: "order", Priority: 10, Combinations: []string{"product", "shipping"}}
	shipping := PromotionCandidate{ID: 1, Method: "automatic", Eligible: true, Currency: "EUR", BenefitMinor: 400, Class: "shipping", Combinations: []string{"product", "order"}}
	for _, tc := range []struct {
		name                       string
		codeAllows, shippingAllows []string
		want                       []int64
	}{
		{"all pairs agree", code.Combinations, shipping.Combinations, []int64{9, 2, 1}},
		{"code vetoes higher priority order offer", []string{"shipping"}, shipping.Combinations, []int64{9, 1}},
		{"shipping vetoes code", code.Combinations, []string{"order"}, []int64{9, 2}},
		{"shipping accepts code but not selected order", code.Combinations, []string{"product"}, []int64{9, 2}},
		{"explicit empty code combines with nothing", []string{}, shipping.Combinations, []int64{9}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := code, shipping
			c.Combinations, s.Combinations = tc.codeAllows, tc.shippingAllows
			got, err := SelectPromotions("EUR", []PromotionCandidate{s, order, c})
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestPromotionSelectionRejectsUnresolvedEvidenceWithoutPartialResult(t *testing.T) {
	valid := PromotionCandidate{ID: 1, Method: "code", Eligible: true, Currency: "USD", BenefitMinor: 50, Class: "order", Combinations: []string{}}
	for _, tc := range []struct {
		name   string
		change func(*PromotionCandidate)
	}{
		{"no confirmed eligibility", func(c *PromotionCandidate) { c.Eligible = false }},
		{"no realizable benefit", func(c *PromotionCandidate) { c.BenefitMinor = 0 }},
		{"negative benefit", func(c *PromotionCandidate) { c.BenefitMinor = -1 }},
		{"no candidate currency", func(c *PromotionCandidate) { c.Currency = "" }},
		{"foreign benefit", func(c *PromotionCandidate) { c.Currency = "CAD" }},
		{"legacy metadata omitted", func(c *PromotionCandidate) { c.Combinations = nil }},
		{"unknown permitted class", func(c *PromotionCandidate) { c.Combinations = []string{"order", "gift"} }},
		{"unknown derived class", func(c *PromotionCandidate) { c.Class = "gift" }},
		{"missing method", func(c *PromotionCandidate) { c.Method = "" }},
		{"unknown ID", func(c *PromotionCandidate) { c.ID = 0 }},
		{"duplicate rule", func(c *PromotionCandidate) { c.ID = valid.ID }},
		{"out of contract priority", func(c *PromotionCandidate) { c.Priority = 1001 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := valid
			other.ID, other.Method = 2, "automatic"
			tc.change(&other)
			got, err := SelectPromotions("USD", []PromotionCandidate{valid, other})
			if err == nil || got != nil {
				t.Fatalf("invalid evidence yielded %v, %v", got, err)
			}
		})
	}
}

func TestPromotionSelectionRequiresResolvedCart(t *testing.T) {
	for _, tc := range []struct {
		currency string
		offers   []PromotionCandidate
	}{
		{"", []PromotionCandidate{}}, {"   ", []PromotionCandidate{}}, {"USD", nil},
	} {
		if got, err := SelectPromotions(tc.currency, tc.offers); err == nil || got != nil {
			t.Fatalf("unresolved cart yielded %v, %v", got, err)
		}
	}
	if got, err := SelectPromotions("USD", []PromotionCandidate{}); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("known empty cart candidates yielded %v, %v", got, err)
	}
}

func TestPromotionSelectionKeepsManualEntryOrder(t *testing.T) {
	a := PromotionCandidate{ID: 7, Method: "code", Eligible: true, Currency: "USD", BenefitMinor: 1, Class: "order", Combinations: []string{}}
	b := a
	b.ID, b.BenefitMinor, b.Priority = 1, 900, 1000
	for _, offers := range [][]PromotionCandidate{{a, b}, {b, a}} {
		want := []int64{offers[0].ID}
		if got, err := SelectPromotions("USD", offers); err != nil || !slices.Equal(got, want) {
			t.Fatalf("got %v, %v; want first entered %v", got, err, want)
		}
	}
}

func TestSelectionIgnoresRuleInputOrder(t *testing.T) {
	a, b := fixedRule(42, 8), fixedRule(8, 6)
	for _, q := range [][]DiscountAllocation{checkQuote(t, a, b), checkQuote(t, b, a)} {
		if len(q) != 2 || q[0].RuleID != 8 || q[0].LineMinor[0] != 3 || q[1].LineMinor[0] != 2 {
			t.Fatal(q)
		}
	}
}
