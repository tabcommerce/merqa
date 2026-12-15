package proptest

import "testing"

// CASE-D8-PROP-ORDER: the order rules arrive in never changes the result.
func TestRuleInputOrderIrrelevant(t *testing.T) {
	gate(t, GenInput, OrderFree, faultInputOrder)
}
