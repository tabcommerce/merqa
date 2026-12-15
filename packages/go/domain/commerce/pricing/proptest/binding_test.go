package proptest

import (
	"testing"

	"tabcommerce.io/domain/commerce/pricing"
)

// Bindings for the implementing lanes. A lane not yet landed stays nil, and the "engine" subtest
// of its properties skips with a QUARANTINE marker naming the lane (roadmap §9A lists them with
// the repository-wide QUARANTINE grep). Binding a lane means setting the variable
// here to an adapter over the lane's public pricing functions and deleting the skip.
var (
	// D1: rule selection, combination, cap, largest-remainder allocation and line tax, as one
	// quote (d1_adapter_test.go).
	boundEngine Engine = d1Engine{}
	// D1: the allocate.go entry point.
	boundAllocator Allocator = pricing.AllocateMinor
	// D2: refund back-allocation of a line's discounts (refund_allocation.go).
	boundDiscountRefunder DiscountRefunder = pricing.RefundDiscounts
)

func engineUnderTest(*testing.T) Engine       { return boundEngine }
func allocatorUnderTest(*testing.T) Allocator { return boundAllocator }

func discountRefunderUnderTest(*testing.T) DiscountRefunder { return boundDiscountRefunder }

// pricingForRefunds prices orders for the refund property with the D1 engine.
func pricingForRefunds() Engine { return boundEngine }

const (
	iterations  = 400   // per property run on the reference model and on a bound engine
	faultBudget = 10000 // draws a fault may take before the checker counts as blind to it
)

// gate runs one property three ways: it holds on the reference model, it rejects every listed
// fault within faultBudget draws of the fixed seed, and it holds on the bound engine.
func gate(t *testing.T, gen func(*Rand) Input, prop func(Engine) Property, faults ...fault) {
	t.Helper()
	cfg := FromEnv(t, iterations)
	t.Logf("seed %d, %d iterations", cfg.Seed, cfg.N)
	t.Run("reference", func(t *testing.T) { Check(t, cfg, gen, prop(Reference())) })
	t.Run("rejects", func(t *testing.T) { rejects(t, gen, prop, faults...) })
	t.Run("engine", func(t *testing.T) { Check(t, cfg, gen, prop(engineUnderTest(t))) })
}

func rejects(t *testing.T, gen func(*Rand) Input, prop func(Engine) Property, faults ...fault) {
	t.Helper()
	for _, f := range faults {
		failure := Find(Config{Seed: DefaultSeed, N: faultBudget}, gen, prop(reference{fault: f}))
		if failure == nil {
			t.Errorf("fault %d slipped through %d draws: the checker does not guard it", f, faultBudget)
			continue
		}
		t.Logf("fault %d caught at seed %d: %v", f, failure.Seed, failure.Err)
	}
}
