package payments_test

import (
	"testing"

	p "tabcommerce.io/domain/payments"
)

func TestRejectUntrustedRefundFacts(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.PaymentCaptured, start)
	native(t, &l, p.SettlePaid, p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}, start)
	w := claim(t, &l, p.ProviderState, start)
	for _, tamper := range []func(*p.Work){
		func(x *p.Work) { x.Command.Attempt.Store = "another" },
		func(x *p.Work) { x.Command.Attempt.Checkout = "other" },
		func(x *p.Work) { x.Command.Attempt.Source = "forged" },
		func(x *p.Work) { x.Command.Digest = "different money" },
		func(x *p.Work) { x.Version++ },
	} {
		changed := w
		tamper(&changed)
		if err := l.ObserveProvider(changed, p.FullRefundConfirmed, start); err == nil {
			t.Fatal("accepted altered refund observation")
		}
	}
	if err := l.ObserveProvider(w, p.FullRefundConfirmed, w.Until); err == nil {
		t.Fatal("accepted expired lease")
	}
	if err := l.ObserveProvider(w, p.PartialRefundConfirmed, start); err != nil {
		t.Fatal(err)
	}
	if err := l.ObserveProvider(w, p.FullRefundConfirmed, start); err == nil {
		t.Fatal("reused spent claim")
	}
	axes(t, &l, p.PartiallyRefunded, p.Deducted, p.Paid, p.Blocked)
}
