package orders

import "testing"

// N-6: the status a shopper page shows follows the money once the whole order is refunded; the key
// is stable and the theme translates it.
func TestShownStatusFollowsAFullRefund(t *testing.T) {
	for _, c := range []struct{ order, funds, status, payment string }{
		{"processing", "paid", "processing", "paid"},
		{"processing", "captured", "processing", "paid"},
		{"processing", "refunded", "refunded", "refunded"},
		{"completed", "refunded", "refunded", "refunded"},
		{"on-hold", "refunded", "refunded", "refunded"},
		{"processing", "partially_refunded", "processing", "partially_refunded"},
		{"completed", "partially_refunded", "completed", "partially_refunded"},
		// What ended the order stays its status; the money is in payment_state.
		{"cancelled", "refunded", "cancelled", "refunded"},
		{"failed", "unpaid", "failed", "failed"},
		{"pending", "unpaid", "pending", "none"},
		{"processing", "unpaid", "processing", "none"},
		{"refunded", "refunded", "refunded", "refunded"},
	} {
		if got := ShownStatus(c.order, c.funds); got != c.status {
			t.Errorf("ShownStatus(%s, %s) = %s, want %s", c.order, c.funds, got, c.status)
		}
		if got := PaymentState(c.order, c.funds); got != c.payment {
			t.Errorf("PaymentState(%s, %s) = %s, want %s", c.order, c.funds, got, c.payment)
		}
	}
	o := &Order{}
	o.OrderState, o.FundsState = "processing", "refunded"
	if got := o.Received("en_US"); got.Status != "refunded" || got.StatusName != "Refunded" || got.PaymentState != "refunded" {
		t.Fatalf("received: %s %s %s", got.Status, got.StatusName, got.PaymentState)
	}
}
