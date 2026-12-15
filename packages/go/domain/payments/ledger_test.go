package payments_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	p "tabcommerce.io/domain/payments"
)

var start = time.Unix(1000, 0).UTC()

func purchase(t *testing.T, method p.Method) p.Ledger {
	t.Helper()
	l, err := p.New(p.Attempt{Store: "store", Checkout: "checkout", Source: "woo-installation:3", Revision: 4, ID: 2, Method: method, ExpiresAt: start.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func claim(t *testing.T, l *p.Ledger, op p.Operation, now time.Time) p.Work {
	t.Helper()
	c := p.Command{Attempt: l.Attempt(), ExpectedVersion: l.Version(), Operation: op, ID: fmt.Sprintf("cmd-%d", l.Version()), Digest: "frozen-semantic-input"}
	w, err := l.Claim(c, now, now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func native(t *testing.T, l *p.Ledger, op p.Operation, n p.Native, now time.Time) {
	t.Helper()
	w := claim(t, l, op, now)
	if err := l.ObserveNative(w, n, now); err != nil {
		t.Fatal(err)
	}
}

func funds(t *testing.T, l *p.Ledger, op p.Operation, f p.ProviderOutcome, now time.Time) {
	t.Helper()
	w := claim(t, l, op, now)
	if err := l.ObserveProvider(w, f, now); err != nil {
		t.Fatal(err)
	}
}

func reservation(now time.Time) p.Native {
	return p.Native{Stock: p.Reserved, Woo: p.Pending, RenewAt: now.Add(20 * time.Second), Until: now.Add(30 * time.Second)}
}

func axes(t *testing.T, l *p.Ledger, f p.Funds, s p.Stock, w p.Projection, e p.Eligibility) {
	t.Helper()
	a := l.Axes()
	if a.Funds != f || a.Stock != s || a.Woo != w || a.Eligibility != e {
		t.Fatalf("axes = %+v; want %s/%s/%s/%s", a, f, s, w, e)
	}
}

func TestIndependentAxes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		outcome     p.ProviderOutcome
		action      p.Operation
		f           p.Funds
		n           p.Native
		eligibility p.Eligibility
	}{
		{"accepted then failed", p.Declined, p.SettleFailed, p.Failed, p.Native{Stock: p.Released, Woo: p.WooFailed}, p.Blocked},
		{"accepted then captured", p.PaymentCaptured, p.SettlePaid, p.Captured, p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}, p.Eligible},
		// The Bridge release restores an accepted transfer's deduction and cancels the on-hold order.
		{"accepted then cancelled", p.PaymentCancelled, p.Release, p.Cancelled, p.Native{Stock: p.Released, Woo: p.WooCancelled}, p.Blocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := purchase(t, p.Online)
			axes(t, &l, p.Unpaid, p.NoStock, p.Absent, p.Blocked)
			native(t, &l, p.Prepare, reservation(start), start)
			funds(t, &l, p.Charge, p.TransferAccepted, start)
			if got := l.Next(start); got != p.SettleAccepted {
				t.Fatalf("accepted: next = %s", got)
			}
			native(t, &l, p.SettleAccepted, p.Native{Stock: p.Deducted, Woo: p.OnHold}, start)
			native(t, &l, p.WooState, p.Native{Stock: p.Deducted, Woo: p.OnHold}, start)
			axes(t, &l, p.Processing, p.Deducted, p.OnHold, p.Blocked)
			if got := l.Next(start); got != p.ProviderState {
				t.Fatalf("already deducted: next = %s", got)
			}
			funds(t, &l, p.ProviderState, tc.outcome, start)
			axes(t, &l, tc.f, p.Deducted, p.OnHold, p.Blocked)
			if got := l.Next(start); got != tc.action {
				t.Fatalf("terminal outcome: next = %s", got)
			}
			native(t, &l, tc.action, tc.n, start)
			axes(t, &l, tc.f, tc.n.Stock, tc.n.Woo, tc.eligibility)
			if got := l.Next(start); got != p.Done {
				t.Fatalf("already settled: next = %s", got)
			}
		})
	}
}

func TestReconcileOriginalCommand(t *testing.T) {
	for _, op := range []p.Operation{p.Prepare, p.Charge} {
		t.Run(string(op), func(t *testing.T) {
			l := purchase(t, p.Online)
			lookup := p.WooState
			if op == p.Charge {
				native(t, &l, p.Prepare, reservation(start), start)
				lookup = p.ProviderState
			}
			first := claim(t, &l, op, start)
			now := first.Until
			if got := l.Next(now); got != lookup {
				t.Fatalf("worker lost: next = %s, want %s", got, lookup)
			}
			for _, change := range []func(*p.Command){func(c *p.Command) { c.ID += "2" }, func(c *p.Command) { c.Digest += "2" }, func(c *p.Command) { c.Attempt.Source = "replacement" }} {
				bad := first.Command
				change(&bad)
				if _, err := l.Claim(bad, now, now.Add(time.Minute)); err == nil {
					t.Fatal("replaced pending command")
				}
			}
			lookupWork, err := l.Claim(first.Command, now, now.Add(time.Minute))
			if err != nil || lookupWork.Action != lookup || lookupWork.Command != first.Command {
				t.Fatalf("recovery = %+v, %v", lookupWork, err)
			}
			if err = l.Unknown(first, now); err == nil {
				t.Fatal("expired worker committed over its successor")
			}
			if err = l.Unknown(lookupWork, now); err != nil || l.Next(now) != lookup {
				t.Fatal("unavailable lookup must keep original command", err)
			}
			retry, err := l.Claim(first.Command, now, now.Add(time.Minute))
			if err != nil || retry.Action != lookup {
				t.Fatal("lookup failed", err)
			}
			if op == p.Charge {
				err = l.ObserveProvider(retry, p.PaymentCaptured, now)
				axes(t, &l, p.Captured, p.Reserved, p.Pending, p.Blocked)
			} else {
				err = l.ObserveNative(retry, reservation(now), now)
				axes(t, &l, p.Unpaid, p.Reserved, p.Pending, p.Blocked)
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExpiryRacesCapture(t *testing.T) {
	expired := start.Add(time.Minute)
	// Money that is already moving cannot be cancelled: its hold outlives the TTL.
	{
		l := purchase(t, p.Online)
		native(t, &l, p.Prepare, reservation(start), start)
		funds(t, &l, p.Charge, p.PaymentProcessing, start)
		if got := l.Next(expired); got != p.Renew {
			t.Fatalf("processing at TTL: next = %s", got)
		}
		renewed := reservation(expired)
		renewed.Renewed = true
		native(t, &l, p.Renew, renewed, expired)
		if got := l.Next(expired); got != p.ProviderState {
			t.Fatalf("renewed processing: next = %s", got)
		}
	}
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	w := claim(t, &l, p.Cancel, expired)
	if err := l.Unknown(w, expired); err != nil {
		t.Fatal(err)
	}
	if got := l.Next(expired); got != p.ProviderState {
		t.Fatalf("ambiguous cancel: next = %s", got)
	}
	w, err := l.Claim(w.Command, expired, expired.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.ObserveProvider(w, p.PaymentCaptured, expired); err != nil {
		t.Fatal(err)
	}
	axes(t, &l, p.Captured, p.Reserved, p.Pending, p.Blocked)
	if got := l.Next(expired); got != p.SettlePaid {
		t.Fatalf("cancel refused as paid: next = %s", got)
	}
}

func TestCapturedWithStockShortfall(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	now := start.Add(time.Minute)
	funds(t, &l, p.Cancel, p.PaymentCancelled, now)
	native(t, &l, p.Release, p.Native{Stock: p.Released, Woo: p.WooCancelled}, now)
	funds(t, &l, p.ProviderState, p.PaymentCaptured, now)
	axes(t, &l, p.Captured, p.Released, p.WooCancelled, p.Blocked)
	native(t, &l, p.SettlePaid, p.Native{Stock: p.Shortfall, Woo: p.OnHold}, now)
	axes(t, &l, p.Captured, p.Shortfall, p.OnHold, p.Blocked)
	if got := l.Next(now); got != p.Review {
		t.Fatalf("paid, cannot ship: next = %s", got)
	}
}

func TestPayPalCaptureRequiresCurrentHold(t *testing.T) {
	l := purchase(t, p.PayPal)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.BuyerApproved, start)
	if got := l.Next(start); got != p.Renew {
		t.Fatalf("approval alone: next = %s", got)
	}
	// A failed renewal can still report the unexpired *old* reservation.
	native(t, &l, p.Renew, reservation(start), start)
	if got := l.Next(start); got != p.ProviderState {
		t.Fatalf("failed PayPal renewal: next = %s, want provider_state", got)
	}
	capture := p.Command{Attempt: l.Attempt(), ExpectedVersion: l.Version(), Operation: p.Capture, ID: "capture", Digest: "approved-payment"}
	if _, err := l.Claim(capture, start, start.Add(time.Second)); err == nil {
		t.Fatal("capture was claimable before requery and successful renewal")
	}
	funds(t, &l, p.ProviderState, p.BuyerApproved, start)
	if l.Next(start) != p.Renew {
		t.Fatal("failed renew authorized capture")
	}
	n := reservation(start.Add(time.Second))
	n.Renewed = true
	native(t, &l, p.Renew, n, start)
	if got := l.Next(n.RenewAt); got != p.Renew {
		t.Fatalf("at renewal boundary: next = %s", got)
	}
	cancelled := l
	funds(t, &cancelled, p.ProviderState, p.PaymentCancelled, start)
	if cancelled.Next(start) != p.Release {
		t.Fatal("buyer cancellation must preclude capture")
	}
	w := claim(t, &l, p.Capture, start)
	if err := l.Unknown(w, start); err != nil {
		t.Fatal(err)
	}
	lookup, err := l.Claim(w.Command, start, start.Add(time.Second))
	if err != nil || lookup.Action != p.ProviderState {
		t.Fatal("capture retry skipped lookup", err)
	}
	if err = l.NotApplied(lookup, start); err != nil {
		t.Fatal(err)
	}
	if l.Next(start) != p.Renew {
		t.Fatal("capture retry skipped fresh renewal")
	}
	native(t, &l, p.Renew, n, start)
	bad := w.Command
	bad.ID = "other"
	if _, err = l.Claim(bad, start, start.Add(time.Second)); err == nil {
		t.Fatal("capture retry changed request ID")
	}
	retry, err := l.Claim(w.Command, start, start.Add(time.Second))
	if err != nil || retry.Action != p.Capture {
		t.Fatal("cannot retry original capture", err)
	}
	if err = l.ObserveProvider(retry, p.PaymentProcessing, start); err != nil {
		t.Fatal(err)
	}
	read := claim(t, &l, p.ProviderState, start)
	if err = l.ObserveProvider(read, p.BuyerApproved, start); err == nil {
		t.Fatal("approval regressed in-flight capture and could mint another request ID")
	}
}

func TestDisputePreservesOtherHolds(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	hold := func(reason p.Holds, add bool) {
		t.Helper()
		if err := l.ObserveHold(l.Attempt(), l.Version(), reason, add); err != nil {
			t.Fatal(err)
		}
	}
	hold(p.ManualReview, true)
	funds(t, &l, p.Charge, p.PaymentCaptured, start)
	paid := p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}
	native(t, &l, p.SettlePaid, paid, start)
	axes(t, &l, p.Captured, p.Deducted, p.Paid, p.Blocked)
	hold(p.Dispute, true)
	old := claim(t, &l, p.WooState, start)
	hold(p.Dispute, false)
	if got := l.Axes().Holds; got != p.ManualReview {
		t.Fatalf("remaining reasons = %v", got)
	}
	if err := l.ObserveNative(old, paid, start); err == nil {
		t.Fatal("late read accepted after hold version changed")
	}
	if err := l.ObserveHold(l.Attempt(), old.Version, p.ManualReview, false); err == nil {
		t.Fatal("stale release cleared current hold")
	}
	axes(t, &l, p.Captured, p.Deducted, p.Paid, p.Blocked)
	hold(p.ManualReview, false)
	w, err := l.Claim(old.Command, start, start.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.ObserveNative(w, paid, start); err != nil {
		t.Fatal(err)
	}
	axes(t, &l, p.Captured, p.Deducted, p.Paid, p.Eligible)
}

func TestOnlyConfirmedRefundAdvancesFunds(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.PaymentCaptured, start)
	paid := p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}
	native(t, &l, p.SettlePaid, paid, start)
	funds(t, &l, p.ProviderState, p.PartialRefundConfirmed, start)
	axes(t, &l, p.PartiallyRefunded, p.Deducted, p.Paid, p.Blocked)
	funds(t, &l, p.ProviderState, p.FullRefundConfirmed, start)
	axes(t, &l, p.Refunded, p.Deducted, p.Paid, p.Blocked)
	w := claim(t, &l, p.ProviderState, start)
	if err := l.ObserveProvider(w, p.PaymentCaptured, start); err == nil {
		t.Fatal("late capture regressed refund")
	}
}

func TestMissingPrepareReceiptCannotStartAnotherOrder(t *testing.T) {
	l := purchase(t, p.Online)
	original := claim(t, &l, p.Prepare, start)
	now := original.Until
	w, err := l.Claim(original.Command, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.ObserveNative(w, p.Native{Stock: p.NoStock, Woo: p.Absent}, now); err != nil {
		t.Fatal(err)
	}
	if got := l.Next(now); got != p.WooState {
		t.Fatalf("status not-found: next = %s", got)
	}
	w, err = l.Claim(original.Command, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.ObserveNative(w, p.Native{Stock: p.NoStock, Woo: p.Draft}, now); err != nil {
		t.Fatal(err)
	}
	if got := l.Next(now); got != p.WooState {
		t.Fatalf("partial prepare with existing draft: next = %s", got)
	}
}

func TestUnexpectedNativePaymentDoesNotAuthorizeMutation(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	native(t, &l, p.WooState, p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}, start)
	axes(t, &l, p.Unpaid, p.Deducted, p.Mismatch, p.Blocked)
	if got := l.Next(start); got != p.Review {
		t.Fatalf("wp-admin drift: next = %s", got)
	}
}

func TestCaptureLeaseCannotOutliveNativeHold(t *testing.T) {
	l := purchase(t, p.PayPal)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.BuyerApproved, start)
	n := reservation(start)
	n.Renewed = true
	native(t, &l, p.Renew, n, start)
	w := claim(t, &l, p.Capture, n.RenewAt.Add(-time.Millisecond))
	if w.Until.After(n.RenewAt) {
		t.Fatal("worker could dispatch capture past native guarantee")
	}
	if err := l.ObserveProvider(w, p.PaymentCaptured, w.Until); err == nil {
		t.Fatal("expired lease committed without requery")
	}
}

func TestSettledStockDriftNeedsReview(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.PaymentCaptured, start)
	paid := p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}
	native(t, &l, p.SettlePaid, paid, start)
	axes(t, &l, p.Captured, p.Deducted, p.Paid, p.Eligible)
	drift := paid
	drift.Stock = p.Released
	for range 2 { // a second identical state read cannot forget the confirmed deduction
		native(t, &l, p.WooState, drift, start)
		if got := l.Next(start); got != p.Review {
			t.Fatalf("stock drift: next = %s, want merchant_review", got)
		}
		axes(t, &l, p.Captured, p.Released, p.Mismatch, p.Blocked)
	}
	native(t, &l, p.WooState, paid, start)
	axes(t, &l, p.Captured, p.Deducted, p.Paid, p.Blocked)
	if err := l.ObserveHold(l.Attempt(), l.Version(), p.ManualReview, false); err != nil {
		t.Fatal(err)
	}
	axes(t, &l, p.Captured, p.Deducted, p.Paid, p.Eligible)
}

func TestExpiredRenewalCannotStarveProviderRequery(t *testing.T) {
	l := purchase(t, p.Online)
	old := reservation(start)
	native(t, &l, p.Prepare, old, start)
	funds(t, &l, p.Charge, p.PaymentProcessing, start)
	now := old.Until.Add(time.Second)
	for _, outcome := range []p.ProviderOutcome{p.PaymentProcessing, p.PaymentCaptured} {
		native(t, &l, p.Renew, old, now)
		if got := l.Next(now); got != p.ProviderState {
			t.Fatalf("expired renewal: next = %s, want provider_state", got)
		}
		lookup := claim(t, &l, p.ProviderState, now)
		if err := l.Unknown(lookup, now); err != nil {
			t.Fatal(err)
		}
		if got := l.Next(now); got != p.ProviderState {
			t.Fatalf("lost lookup: next = %s", got)
		}
		retry, err := l.Claim(lookup.Command, now, now.Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := l.ObserveProvider(retry, outcome, now); err != nil {
			t.Fatal(err)
		}
	}
	axes(t, &l, p.Captured, p.Reserved, p.Pending, p.Blocked)
	native(t, &l, p.SettlePaid, p.Native{Stock: p.Shortfall, Woo: p.OnHold}, now)
	axes(t, &l, p.Captured, p.Shortfall, p.OnHold, p.Blocked)
	if got := l.Next(now); got != p.Review {
		t.Fatalf("late capture with no stock: next = %s", got)
	}
}

func TestStaleCommandCannotDispatch(t *testing.T) {
	l := purchase(t, p.Online)
	c := p.Command{Attempt: l.Attempt(), Operation: p.Prepare, ExpectedVersion: l.Version(), ID: "prepare", Digest: "quote"}
	if err := l.ObserveHold(l.Attempt(), l.Version(), p.ManualReview, true); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Claim(c, start, start.Add(time.Minute)); err == nil {
		t.Fatal("new command based on stale version dispatched")
	}
}

func TestAcceptedDeductionDriftStillTracksFunds(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.TransferAccepted, start)
	native(t, &l, p.SettleAccepted, p.Native{Stock: p.Deducted, Woo: p.OnHold}, start)
	drift := p.Native{Stock: p.Released, Woo: p.OnHold}
	for range 2 {
		native(t, &l, p.WooState, drift, start)
		if got := l.Next(start); got != p.ProviderState {
			t.Fatalf("transfer with drift: next = %s, want provider_state", got)
		}
		axes(t, &l, p.Processing, p.Released, p.Mismatch, p.Blocked)
		if l.Axes().Holds != p.ManualReview|p.UnconfirmedTransfer {
			t.Fatalf("holds = %v", l.Axes().Holds)
		}
		funds(t, &l, p.ProviderState, p.PaymentProcessing, start)
	}
	for _, tc := range []struct {
		outcome p.ProviderOutcome
		funds   p.Funds
	}{{p.PaymentCaptured, p.Captured}, {p.Declined, p.Failed}} {
		terminal := l
		funds(t, &terminal, p.ProviderState, tc.outcome, start)
		native(t, &terminal, p.WooState, drift, start)
		axes(t, &terminal, tc.funds, p.Released, p.Mismatch, p.Blocked)
		if got := terminal.Next(start); got != p.Review {
			t.Fatalf("%s after drift: next = %s", tc.funds, got)
		}
	}
}

func TestUnknownRenewalSharesLookupTurns(t *testing.T) {
	for _, method := range []p.Method{p.Online, p.PayPal} {
		t.Run(string(method), func(t *testing.T) {
			l := purchase(t, method)
			old := reservation(start)
			native(t, &l, p.Prepare, old, start)
			outcome := p.PaymentProcessing
			if method == p.PayPal {
				outcome = p.BuyerApproved
			}
			funds(t, &l, p.Charge, outcome, start)
			renew := claim(t, &l, p.Renew, old.RenewAt)
			if err := l.Unknown(renew, old.RenewAt); err != nil {
				t.Fatal(err)
			}
			now := old.Until.Add(time.Second)
			original := map[p.Operation]p.Command{p.WooState: renew.Command}
			reads := map[p.Operation]int{}
			for i := range 12 { // ten lost reads, then both authorities respond
				capture := p.Command{Attempt: l.Attempt(), ExpectedVersion: l.Version(), Operation: p.Capture, ID: "new-capture", Digest: "approved"}
				if _, err := l.Claim(capture, now, now.Add(time.Second)); err == nil {
					t.Fatal("unresolved renewal authorized capture")
				}
				op := l.Next(now)
				if op != p.ProviderState && op != p.WooState {
					t.Fatalf("unknown renewal: next = %s", op)
				}
				if _, ok := original[op]; !ok {
					original[op] = p.Command{Attempt: l.Attempt(), ExpectedVersion: l.Version(), Operation: p.ProviderState, ID: "requery", Digest: "original-payment"}
				}
				w, err := l.Claim(original[op], now, now.Add(time.Second))
				if err != nil || w.Action != op || w.Command != original[op] {
					t.Fatalf("original lookup = %+v, %v", w, err)
				}
				if i < 10 {
					reads[op]++
					err = l.Unknown(w, now)
				} else if op == p.WooState {
					n := reservation(now)
					n.Renewed = true
					err = l.ObserveNative(w, n, now)
				} else {
					err = l.ObserveProvider(w, outcome, now)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if reads[p.WooState] != 5 || reads[p.ProviderState] != 5 {
				t.Fatalf("lookup turns: %v", reads)
			}
			if method == p.PayPal && l.Next(now) == p.Renew {
				n := reservation(now)
				n.Renewed = true
				native(t, &l, p.Renew, n, now)
			}
			want := p.ProviderState
			if method == p.PayPal {
				want = p.Capture
			}
			if got := l.Next(now); got != want {
				t.Fatalf("recovered: next = %s, want %s", got, want)
			}
		})
	}
}

func TestPartialSettlementKeepsOriginalCommand(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.PaymentCaptured, start)
	w := claim(t, &l, p.SettlePaid, start)
	now := w.Until
	lookup, err := l.Claim(w.Command, now, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.ObserveNative(lookup, p.Native{Stock: p.Deducted, Woo: p.OnHold}, now); err != nil {
		t.Fatal(err)
	}
	if got := l.Next(now); got != p.WooState {
		t.Fatalf("deduction without payment receipt: next = %s", got)
	}
	lookup, err = l.Claim(w.Command, now, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err = l.ObserveNative(lookup, p.Native{Stock: p.Deducted, Woo: p.Paid, PaidMarker: true}, now); err != nil {
		t.Fatal(err)
	}
	axes(t, &l, p.Captured, p.Deducted, p.Paid, p.Eligible)
}

// An attempt still waiting for the shopper at its expiry is abandoned: the
// provider is asked to cancel, and only its confirmation releases the hold.
// Renewing forever would keep the last unit from every other buyer.
func TestExpiredActionIsCancelledThenReleased(t *testing.T) {
	expired := start.Add(time.Minute)
	for name, tc := range map[string]struct {
		method  p.Method
		outcome p.ProviderOutcome
	}{
		"card challenge":       {p.Online, p.ActionRequired},
		"unapproved PayPal":    {p.PayPal, p.ActionRequired},
		"approved, uncaptured": {p.PayPal, p.BuyerApproved},
	} {
		t.Run(name, func(t *testing.T) {
			l := purchase(t, tc.method)
			native(t, &l, p.Prepare, reservation(start), start)
			funds(t, &l, p.Charge, tc.outcome, start)
			if got := l.Next(expired.Add(-time.Nanosecond)); got == p.Cancel || got == p.Release {
				t.Fatalf("before the TTL: next = %s", got)
			}
			// The hold is due for renewal and the last renewal failed: neither may
			// postpone the cancellation, or a lost hold would never end the attempt.
			native(t, &l, p.Renew, reservation(start), expired.Add(-time.Second))
			funds(t, &l, p.ProviderState, tc.outcome, expired)
			if got := l.Next(expired); got != p.Cancel {
				t.Fatalf("at the TTL: next = %s, want cancel", got)
			}
			w := claim(t, &l, p.Cancel, expired)
			if err := l.Unknown(w, expired); err != nil {
				t.Fatal(err)
			}
			// No answer is not a cancellation: keep the hold and ask again.
			axes(t, &l, p.RequiresAction, p.Reserved, p.Pending, p.Blocked)
			if got := l.Next(expired); got != p.Renew {
				t.Fatalf("cancel without an answer: next = %s, want renew", got)
			}
			renewed := reservation(expired)
			renewed.Renewed = true
			native(t, &l, p.Renew, renewed, expired)
			if got := l.Next(expired); got != p.ProviderState {
				t.Fatalf("held while the cancel is unresolved: next = %s", got)
			}
			paid := l
			lookup, err := paid.Claim(w.Command, expired, expired.Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			if err := paid.ObserveProvider(lookup, p.PaymentCaptured, expired); err != nil || paid.Next(expired) != p.SettlePaid {
				t.Fatalf("payment that beat the cancel: next = %s (%v)", paid.Next(expired), err)
			}
			if lookup, err = l.Claim(w.Command, expired, expired.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if err := l.ObserveProvider(lookup, p.PaymentCancelled, expired); err != nil {
				t.Fatal(err)
			}
			if got := l.Next(expired); got != p.Release {
				t.Fatalf("confirmed cancellation: next = %s, want release", got)
			}
			capture := p.Command{Attempt: l.Attempt(), ExpectedVersion: l.Version(), Operation: p.Capture, ID: "late-capture", Digest: "approved-payment"}
			if _, err := l.Claim(capture, expired, expired.Add(time.Second)); err == nil {
				t.Fatal("capture was claimable after the cancellation")
			}
			native(t, &l, p.Release, p.Native{Stock: p.Released, Woo: p.WooCancelled}, expired)
			axes(t, &l, p.Cancelled, p.Released, p.WooCancelled, p.Blocked)
			if got := l.Next(expired); got != p.Done {
				t.Fatalf("released: next = %s", got)
			}
		})
	}
	// An accepted transfer already deducted stock on an on-hold order and has
	// no shopper to wait for: it ends only on the provider's terminal answer.
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.TransferAccepted, start)
	native(t, &l, p.SettleAccepted, p.Native{Stock: p.Deducted, Woo: p.OnHold}, start)
	if got := l.Next(expired.Add(time.Hour)); got != p.ProviderState {
		t.Fatalf("accepted transfer after the TTL: next = %s", got)
	}
}

// A provider may answer the cancel with the same open state: a Mollie payment
// that is not cancelable yet stays payable until Mollie expires it. The hold
// must outlive that, and the cancel must still be asked again.
func TestExpiredAttemptTheProviderWillNotCancelKeepsItsHold(t *testing.T) {
	expired := start.Add(time.Minute)
	for name, tc := range map[string]struct {
		method  p.Method
		outcome p.ProviderOutcome
	}{
		"card challenge":       {p.Online, p.ActionRequired},
		"approved, uncaptured": {p.PayPal, p.BuyerApproved},
	} {
		t.Run(name, func(t *testing.T) {
			l := purchase(t, tc.method)
			native(t, &l, p.Prepare, reservation(start.Add(30*time.Second)), start) // renewal due 10s before the TTL
			funds(t, &l, p.Charge, tc.outcome, start)
			funds(t, &l, p.Cancel, tc.outcome, expired)
			axes(t, &l, p.RequiresAction, p.Reserved, p.Pending, p.Blocked)
			if got := l.Next(expired); got != p.Renew {
				t.Fatalf("still open after the cancel, hold due: next = %s, want renew", got)
			}
			renewed := reservation(expired)
			renewed.Renewed = true
			native(t, &l, p.Renew, renewed, expired)
			// Renewed and not due: ask again, never capture or release.
			for range 2 {
				if got := l.Next(expired); got != p.Cancel {
					t.Fatalf("held: next = %s, want cancel", got)
				}
				funds(t, &l, p.Cancel, tc.outcome, expired)
			}
			due := expired.Add(20 * time.Second)
			if got := l.Next(due); got != p.Renew {
				t.Fatalf("hold due again: next = %s, want renew", got)
			}
			// A quarantined order is never renewed, so the cancel cannot wait for its renewal.
			gone := l
			native(t, &gone, p.WooState, p.Native{Stock: p.Reserved, Woo: p.Absent, RenewAt: due, Until: due.Add(time.Second)}, due)
			if got := gone.Next(due); got != p.Cancel {
				t.Fatalf("order missing, hold due: next = %s, want cancel", got)
			}
			// Nor can a renewal whose lost reply is later proven to have had no effect.
			lost := l
			w := claim(t, &lost, p.Renew, due)
			if err := lost.Unknown(w, due); err != nil {
				t.Fatal(err)
			}
			lookup, err := lost.Claim(w.Command, due, due.Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			if err := lost.NotApplied(lookup, due); err != nil {
				t.Fatal(err)
			}
			funds(t, &lost, p.ProviderState, tc.outcome, due)
			if got := lost.Next(due); got != p.Cancel {
				t.Fatalf("after a renewal that was not applied: next = %s, want cancel", got)
			}
			// A renewal that did not move the lease must not starve the cancel either.
			native(t, &l, p.Renew, reservation(expired), due)
			funds(t, &l, p.ProviderState, tc.outcome, due)
			if got := l.Next(due); got != p.Cancel {
				t.Fatalf("after a failed renewal: next = %s, want cancel", got)
			}
			funds(t, &l, p.Cancel, p.PaymentCancelled, due)
			if got := l.Next(due); got != p.Release {
				t.Fatalf("confirmed cancellation: next = %s, want release", got)
			}
		})
	}
}

// An accepted transfer is exempt from the expiry cancel because its money is
// moving. A buyer approval on top of it would make a capture claimable after
// the TTL, so that contradictory answer is refused instead of recorded.
func TestAcceptedTransferCannotAlsoBeBuyerApproved(t *testing.T) {
	l := purchase(t, p.PayPal)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.TransferAccepted, start)
	w := claim(t, &l, p.ProviderState, start)
	if err := l.ObserveProvider(w, p.BuyerApproved, start); !errors.Is(err, p.ErrConflict) {
		t.Fatalf("buyer approval of an accepted transfer: %v", err)
	}
	if got := l.Next(start.Add(time.Hour)); got == p.Capture || got == p.Renew || got == p.Cancel {
		t.Fatalf("accepted transfer after the TTL: next = %s", got)
	}
}

// An attempt that expired before any order existed has nothing to release.
func TestAttemptCancelledBeforeAnyOrderIsDone(t *testing.T) {
	expired := start.Add(time.Minute)
	l := purchase(t, p.Online)
	if got := l.Next(expired); got != p.Cancel {
		t.Fatalf("expired, nothing prepared: next = %s", got)
	}
	funds(t, &l, p.Cancel, p.PaymentCancelled, expired)
	axes(t, &l, p.Cancelled, p.NoStock, p.Absent, p.Blocked)
	if got := l.Next(expired); got != p.Done {
		t.Fatalf("cancelled without an order: next = %s, want done", got)
	}
	// A prepare whose receipt was lost may have created the order: read it first.
	l = purchase(t, p.Online)
	w := claim(t, &l, p.Prepare, start)
	if err := l.Unknown(w, start); err != nil {
		t.Fatal(err)
	}
	if got := l.Next(expired); got != p.WooState {
		t.Fatalf("expired with an unresolved prepare: next = %s, want woo_state", got)
	}
	lookup, err := l.Claim(w.Command, expired, expired.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.ObserveNative(lookup, reservation(start), expired); err != nil {
		t.Fatal(err)
	}
	funds(t, &l, p.Cancel, p.PaymentCancelled, expired)
	if got := l.Next(expired); got != p.Release {
		t.Fatalf("cancelled with a prepared order: next = %s, want release", got)
	}
}

// The same instant read back from PostgreSQL in another zone, or carrying a
// monotonic reading, is the same attempt, command and lease.
func TestSameInstantIsTheSameAttempt(t *testing.T) {
	local := time.Now().Add(time.Minute) // wall and monotonic readings, local zone
	l, err := p.New(p.Attempt{Store: "store", Checkout: "checkout", Source: "woo-installation:3", Revision: 4, ID: 2, Method: p.Online, ExpiresAt: local})
	if err != nil {
		t.Fatal(err)
	}
	stored := l.Attempt()
	stored.ExpiresAt = local.Round(0).In(time.FixedZone("pg", 2*60*60))
	now := local.Add(-time.Minute)
	c := p.Command{Attempt: stored, ExpectedVersion: l.Version(), Operation: p.Prepare, ID: "prepare", Digest: "frozen-semantic-input"}
	w, err := l.Claim(c, now, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("same attempt in another zone: %v", err)
	}
	reread := w
	reread.Until = w.Until.Round(0).UTC()
	reread.Command.Attempt.ExpiresAt = local
	if err := l.Unknown(reread, now); err != nil {
		t.Fatalf("same lease in another zone: %v", err)
	}
	if _, err := l.Claim(reread.Command, now, now.Add(time.Second)); err != nil {
		t.Fatalf("original command in another zone: %v", err)
	}
	if err := l.ObserveHold(stored, l.Version(), p.Dispute, true); err != nil {
		t.Fatalf("hold for the same attempt: %v", err)
	}
	later := stored
	later.ExpiresAt = stored.ExpiresAt.Add(time.Nanosecond)
	if err := l.ObserveHold(later, l.Version(), p.Dispute, false); err == nil {
		t.Fatal("another expiry is another attempt")
	}
}

func TestManualReconfirmationNeedsObservedChallengeAndLiveReservation(t *testing.T) {
	l := purchase(t, p.Online)
	native(t, &l, p.Prepare, reservation(start), start)
	funds(t, &l, p.Charge, p.CardChallenge, start)
	funds(t, &l, p.ProviderState, p.CardConfirmation, start)
	if l.Next(start) != p.Reconfirm {
		t.Fatal(l.Next(start))
	}
	b, err := l.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	l, err = p.Restore(l.Attempt(), b)
	if err != nil || l.Next(start) != p.Reconfirm {
		t.Fatal(err)
	}
	w := claim(t, &l, p.Reconfirm, start)
	if err = l.Unknown(w, start); err != nil {
		t.Fatal(err)
	}
	if l.Next(start) != p.ProviderState {
		t.Fatal("uncertain card write was rescheduled")
	}
	original, _ := l.OriginalCommand(p.ProviderState)
	observed, err := l.Claim(original, start, start.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if l.ObserveProvider(observed, p.CardConfirmation, start) == nil {
		t.Fatal("unresolved confirmation became another write")
	}
	if err = l.ObserveProvider(observed, p.PaymentCaptured, start); err != nil || l.Next(start) != p.SettlePaid {
		t.Fatal(err)
	}
	other := purchase(t, p.Online)
	native(t, &other, p.Prepare, reservation(start), start)
	if other.ObserveProvider(claim(t, &other, p.Charge, start), p.CardConfirmation, start) == nil {
		t.Fatal("confirmation without witnessed challenge")
	}
}
