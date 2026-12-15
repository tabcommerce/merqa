package expr

import (
	"context"
	"testing"
)

func TestCostLimitsAtSaveAndEval(t *testing.T) {
	const nested = "cart.lines.exists(x,cart.lines.exists(y,x.quantity == y.quantity))"
	if r := Validate(nested); r.Valid || r.EstimatedCost <= staticLimit {
		t.Fatal(r)
	}
	const rule = "cart.lines.all(x,x.quantity >= 0)"
	lines := make([]Line, maxItems)
	for i := range lines {
		lines[i].Tags = []string{}
	}
	if !Validate(rule).Valid || Eligible(context.Background(), rule, Snapshot{Cart: &Cart{Lines: lines}}) {
		t.Fatal(Validate(rule))
	}
}
