package proptest

import "testing"

// CASE-D8-PROP-REFUND: partial refunds never exceed what a line paid, refunding every unit
// returns exactly what was paid, and each step attributes the refunded money back to the line's
// discounts as their share rounded down, in full once the line is refunded in full.
//
// The money each step gives back is the orders module's (services/api/internal/modules/orders,
// proven end to end by services/server/e2e/discounts TestPartialRefundsEndToEnd); here the
// reference refunder supplies it, and the engine subtest binds D2's attribution.
func TestPartialRefundsSumToPaid(t *testing.T) {
	cfg := FromEnv(t, iterations)
	prop := func(rf Refunder, attr DiscountRefunder) Property {
		return RefundsSumToPaid(pricingForRefunds(), rf, attr)
	}
	t.Run("reference", func(t *testing.T) { Check(t, cfg, GenInput, prop(ReferenceRefunder(), ReferenceDiscountRefunder())) })
	t.Run("rejects", func(t *testing.T) {
		for _, f := range []fault{faultRefundPerStep, faultRefundRoundUpPerStep} {
			if Find(Config{Seed: DefaultSeed, N: faultBudget}, GenInput, prop(reference{fault: f}, nil)) == nil {
				t.Errorf("refund fault %d slipped through", f)
			}
		}
		for _, f := range []fault{faultAttrForgets, faultAttrRoundUp} {
			failure := Find(Config{Seed: DefaultSeed, N: faultBudget}, GenInput, prop(ReferenceRefunder(), reference{fault: f}.attribute))
			if failure == nil {
				t.Errorf("attribution fault %d slipped through", f)
				continue
			}
			t.Logf("attribution fault %d caught at seed %d: %v", f, failure.Seed, failure.Err)
		}
	})
	t.Run("engine", func(t *testing.T) { Check(t, cfg, GenInput, prop(ReferenceRefunder(), discountRefunderUnderTest(t))) })
}
