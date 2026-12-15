package expr

import (
	"strings"
	"testing"
)

func TestSaveRejectsInvalidExpressions(t *testing.T) {
	for _, s := range []string{"unknown", "cart.foo == 1", "cart.currency == 3", "1", strings.Repeat("x", 4097)} {
		r := Validate(s)
		if r.Valid || len(r.Errors) == 0 || r.Errors[0].Line < 1 || r.Errors[0].Column < 1 {
			t.Fatalf("%q: %+v", s, r)
		}
	}
	r := Validate("cart.subtotal_minor > 5")
	if !r.Valid || r.EstimatedCost == 0 {
		t.Fatal(r)
	}
}
