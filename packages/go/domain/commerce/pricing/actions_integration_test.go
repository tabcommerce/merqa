package pricing

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

func TestVersionedActionsReachDiscountQuote(t *testing.T) {
	for _, tc := range []struct {
		action   string
		lines    []int64
		shipping int64
	}{
		{`{"kind":"bundle","components":[{"variant":1,"quantity":1},{"variant":2,"quantity":2}],"amount_minor":201}`, []int64{33, 66}, 0},
		{`{"kind":"tiered","steps":[{"minimum":2,"amount":90},{"minimum":4,"amount":75}]}`, []int64{10, 20}, 0},
		{`{"kind":"spend_get","threshold":300,"basis":"before","amount_minor":20}`, []int64{7, 13}, 0},
		{`{"kind":"gift_loop","gift_variant":9,"buy":2,"get":1}`, []int64{0, 0, 70}, 0},
		{`{"kind":"shipping_offer","zones":["US"],"methods":["ground"]}`, []int64{0, 0}, 80},
		{`{"kind":"buy_get","buy":1,"get":1,"basis_points":10000}`, []int64{100, 0}, 0},
	} {
		t.Run(tc.action, func(t *testing.T) {
			raw := []byte(fmt.Sprintf(`{"version":2,"action":%s}`, tc.action))
			writable, err := DecodeDefinition(raw)
			if err != nil {
				t.Fatal(err)
			}
			persisted, err := json.Marshal(writable)
			if err != nil {
				t.Fatal(err)
			}
			d, err := CompileDefinition(persisted)
			if err != nil {
				t.Fatal(err)
			}
			c := actionCart(1, 2)
			c.ActionFacts = ActionFacts{Zone: "US", Method: "ground", Gifts: map[int64]PromotionGiftStock{9: {UnitMinor: 70, Available: 1}}}
			got, err := QuoteDiscounts(c, []DiscountRule{{ID: 1, Combinable: true, Definition: d}})
			if err != nil || len(got) != 1 || !slices.Equal(got[0].LineMinor, tc.lines) || got[0].ShippingMinor != tc.shipping {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestMixedActionsSelectOnExpandedPayableAndIsolateInventory(t *testing.T) {
	cart := actionCart(3)
	cart.ActionFacts.Gifts = map[int64]PromotionGiftStock{9: {Available: 1, UnitMinor: 70}}
	gift, err := CompileDefinition([]byte(`{"version":2,"action":{"kind":"gift_loop","gift_variant":9,"buy":2,"get":2}}`))
	if err != nil || gift.GiftVariant() != 9 {
		t.Fatal(gift, err)
	}
	g := DiscountRule{ID: 1, Definition: gift, Combinable: true, ExclusiveGroup: "choice"}
	fixed := fixedRule(2, 20)
	fixed.ExclusiveGroup = "choice"
	more := fixedRule(3, 10)
	// The delivery callback waives 30 on the expanded basket. The gift has
	// zero net merchandise cost; without delivery the fixed discount wins.
	payable := func(trial ActionQuote) (int64, error) {
		due, err := snapshotPayable(trial)
		if len(trial.Cart.Lines) == 2 {
			due -= 30
		}
		return due, err
	}
	for _, single := range []bool{false, true} {
		g.Combinable = !single
		fixed.Combinable = !single
		q, err := QuoteDiscountCart(cart, []DiscountRule{fixed, g, more}, payable)
		if err != nil || len(q.Cart.Lines) != 2 || q.Shortfalls[1] != 1 || q.GiftLines[1] != 1 || !slices.Equal(q.Occupied[1], []int64{2}) || !slices.Equal(q.Allocations[0].LineMinor, []int64{0, 70}) {
			t.Fatalf("%+v %v", q, err)
		}
		if !single && (len(q.Allocations) != 2 || !slices.Equal(q.Allocations[1].LineMinor, []int64{10, 0})) {
			t.Fatal(q)
		}
		if single && len(q.Allocations) != 1 {
			t.Fatal(q)
		}
	}
	q, err := QuoteDiscountCart(cart, []DiscountRule{g, fixed, more}, nil)
	if err != nil || len(q.Cart.Lines) != 1 || q.Allocations[0].RuleID != 2 || len(q.Occupied) != 0 || len(q.Shortfalls) != 0 || cart.ActionFacts.Gifts[9].Available != 1 {
		t.Fatal(q, err)
	}
}

func TestMixedActionsShareRemainingPaidBalance(t *testing.T) {
	fixed := fixedRule(1, 40)
	d, err := CompileDefinition([]byte(`{"version":2,"action":{"kind":"tiered","steps":[{"minimum":2,"amount":75}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	q, err := QuoteDiscountCart(actionCart(2), []DiscountRule{{ID: 2, Definition: d, Combinable: true}, fixed}, nil)
	if err != nil || len(q.Allocations) != 2 || q.Allocations[0].saving() != 40 || q.Allocations[1].saving() != 10 || !slices.Equal(q.Occupied[2], []int64{2}) {
		t.Fatal(q, err)
	}
}

func TestVersionedActionsRejectInvalidWrites(t *testing.T) {
	for _, raw := range []string{
		`{"version":1,"action":{"kind":"shipping_offer","zones":["US"],"methods":["ground"]}}`,
		`{"version":2,"action":{"kind":"gift_loop","gift_variant":9,"buy":0,"get":2}}`,
		`{"version":2,"action":{"kind":"tiered","steps":[{"minimum":3,"amount":70},{"minimum":2,"amount":50}]}}`,
		`{"version":2,"action":{"kind":"bundle","amount_minor":100,"components":[{"variant":1,"quantity":1},{"variant":1,"quantity":1}]}}`,
		`{"version":2,"action":{"kind":"bundle","components":[{"variant":1,"quantity":1}]}}`,
		`{"version":2,"action":{"kind":"tiered","steps":[{"minimum":2}]}}`,
		`{"version":2,"action":{"kind":"spend_get","threshold":10,"basis":"after","amount_minor":100,"gift_variant":9,"get":1}}`,
		`{"version":2,"action":{"kind":"shipping_offer","zones":["US"],"methods":[]}}`,
		`{"version":2,"action":{"kind":"fixed","amount_minor":5,"zones":["US"]}}`,
	} {
		if _, err := CompileDefinition([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestShortfallOnStandaloneGift(t *testing.T) {
	c := actionCart(2)
	c.ActionFacts.Gifts = map[int64]PromotionGiftStock{9: {Available: 0, UnitMinor: 70}}
	gift, err := CompileDefinition([]byte(`{"version":2,"action":{"kind":"spend_get","threshold":100,"basis":"after","gift_variant":9,"get":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	q, err := QuoteDiscountCart(c, []DiscountRule{{ID: 7, Definition: gift}}, nil)
	if err != nil || len(q.Allocations) != 0 || len(q.GiftLines) != 0 || q.Shortfalls[7] != 1 {
		t.Fatal(q, err)
	}
}

func TestExplicitZeroBundlePriceSurvivesPersistence(t *testing.T) {
	raw := []byte(`{"version":2,"action":{"kind":"bundle","components":[{"variant":1,"quantity":1}],"amount_minor":0}}`)
	d, err := DecodeDefinition(raw)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CompileDefinition(stored); err != nil {
		t.Fatal(err, string(stored))
	}
}
