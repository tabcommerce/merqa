package proptest

import "testing"

// CASE-D8-PROP-CAP: a capped rule never takes more than its cap, and a lone capped rule takes
// exactly min(uncapped, cap).
func TestCapAlwaysHolds(t *testing.T) {
	t.Run("mixed", func(t *testing.T) { gate(t, GenInput, CapHolds, faultIgnoreCap) })
	t.Run("single", func(t *testing.T) { gate(t, GenSingleRuleInput, CapHolds, faultIgnoreCap) })
}

// CASE-D8-PROP-EXCLUSIVE: at most one rule per exclusive group applies, non-combinable rules
// apply alone, and a one-group cart gets at least the best single member.
func TestExclusiveGroupAtMostOne(t *testing.T) {
	t.Run("mixed", func(t *testing.T) { gate(t, GenInput, ExclusiveAtMostOne, faultIgnoreGroups) })
	t.Run("one-group", func(t *testing.T) { gate(t, GenGroupInput, ExclusiveAtMostOne, faultIgnoreGroups) })
}
