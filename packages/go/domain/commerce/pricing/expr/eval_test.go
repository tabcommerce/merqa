package expr

import (
	"context"
	"testing"
)

func TestRuntimeErrorsAreIneligible(t *testing.T) {
	before := ErrorsTotal()
	for _, s := range []string{"1 / cart.subtotal_minor > 0", "cart.lines[0].quantity > 0", "customer.logged_in"} {
		if !Validate(s).Valid || Eligible(context.Background(), s, Snapshot{Cart: &Cart{Lines: []Line{}}}) {
			t.Fatal(s)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if Eligible(ctx, "true", Snapshot{}) || ErrorsTotal() != before+4 {
		t.Fatal("failure accounting")
	}
}

func TestExpiredDeadlineIsIneligible(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	if Eligible(ctx, "true", Snapshot{}) {
		t.Fatal("expired evaluation qualified")
	}
}
