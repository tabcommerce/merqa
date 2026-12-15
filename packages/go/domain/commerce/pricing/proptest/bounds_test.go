package proptest

import "testing"

// CASE-D8-PROP-LINE-BOUND: no line or rule share exceeds its base or goes negative.
func TestLineDiscountUpperBound(t *testing.T) {
	gate(t, GenInput, LineBound, faultUncappedFixed)
}

// CASE-D8-PROP-TAX-BOUND: tax after discount is neither negative nor above the tax before it.
func TestTaxLineUpperBound(t *testing.T) {
	gate(t, GenInput, TaxBound, faultCeilTaxAfter, faultUncappedFixed)
}
