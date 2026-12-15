package expr

import (
	"context"
	"testing"
	"time"
)

func TestEnvironmentIsReadOnlySnapshot(t *testing.T) {
	s := Snapshot{Cart: &Cart{Currency: "EUR", Lines: []Line{{Quantity: 2, Tags: []string{}}}}, Customer: &Customer{Tags: []string{"member"}}, Market: "DE", Now: time.Unix(42, 0)}
	const rule = "cart.lines.exists(l, l.quantity == 2) && customer.tags.exists(t, t == 'member') && market == 'DE' && now == timestamp(42)"
	for range 4 {
		if !Eligible(context.Background(), rule, s) {
			t.Fatal(Validate(rule))
		}
	}
	if Validate("http.get('x') == 'y'").Valid {
		t.Fatal("unexpected I/O function")
	}
}
