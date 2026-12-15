package payments_test

import (
	p "tabcommerce.io/domain/payments"
	"testing"
)

func TestVerifiedResolutionPreservesDisputeAndRequiresOriginalAxes(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.PaymentCaptured, start)
	native(t, &l, p.SettlePaid, p.Native{Stock: p.Shortfall, Woo: p.Pending, Holds: p.StockShortfall | p.Dispute}, start)
	old := l.Version()
	proof := p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true, Holds: p.Dispute}
	for _, bad := range []p.Native{{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}, {Stock: p.Reserved, Woo: p.Paid, PaidMarker: true, Holds: p.Dispute}} {
		if err := l.ResolveReview(l.Attempt(), old, p.Replenish, p.StockShortfall|p.Dispute, bad); err == nil {
			t.Fatal("unwitnessed resolution accepted")
		}
	}
	if err := l.ResolveReview(l.Attempt(), old, p.Replenish, p.StockShortfall|p.Dispute, proof); err != nil || l.Axes().Holds != p.Dispute || l.Axes().Eligibility != p.Blocked {
		t.Fatal(l.Axes(), err)
	}
	if err := l.ResolveReview(l.Attempt(), old, p.Replenish, p.StockShortfall|p.Dispute, proof); err == nil {
		t.Fatal("stale revision accepted")
	}
}
