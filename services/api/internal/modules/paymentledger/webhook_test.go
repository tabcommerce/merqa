package paymentledger

import (
	"context"
	"errors"
	"testing"

	p "tabcommerce.io/platform/payments"
)

// Refund is deliberately absent: a callback must only use lookup operations.
type noticeReader struct {
	RefundProvider
	read func(p.Attempt, p.RefundClaim, string) (p.RefundObservation, error)
}

func (r noticeReader) LookupRefund(_ context.Context, a p.Attempt, c p.RefundClaim, ref string) (p.RefundObservation, error) {
	return r.read(a, c, ref)
}

func TestRequeryWinsOverEventOrder(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	merchant := "acct_" + r.Store.String()
	event := ProviderNotice{Provider: "stripe", Mode: "test", Account: merchant, Payment: "pi_1", Refund: "re_verified"}
	reads := 0
	state := p.RefundPending
	resolve := func(_ context.Context, m p.Merchant) (RefundProvider, error) {
		if m.Store != r.Store.String() || m.Account != merchant || m.Generation != 1 || m.Source != "woo-old:3" {
			t.Fatal("event selected wrong grant")
		}
		return noticeReader{read: func(a p.Attempt, c p.RefundClaim, ref string) (p.RefundObservation, error) {
			reads++
			if a.Checkout != "purchase" || c.Command != r.Command.String() || c.Payment != "pi_1" || c.Amount.Minor != 644 || ref != "re_verified" {
				t.Fatal("provider read escaped original intent")
			}
			return p.RefundObservation{Amount: c.Amount, Reference: ref, State: state}, nil
		}}, nil
	}
	check := func(want string, n int) {
		t.Helper()
		if err := RequeryNotifiedRefund(ctx, db, event, resolve); err != nil {
			t.Fatal(err)
		}
		got, err := ClaimRefund(ctx, db, r)
		if err != nil || got.State != want || reads != n {
			t.Fatalf("got %v %v, reads %d; want %s, %d", got, err, reads, want, n)
		}
	}
	check("pending", 0) // No provider dispatch yet, even with a valid event.
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_refunds SET dispatch_started=true, refund_reference='re_verified'`); err != nil {
		t.Fatal(err)
	}
	check("pending", 1)
	state = p.RefundSucceeded
	check("confirmed", 2)
	state = p.RefundFailed
	check("confirmed", 2)
}

func TestEventRequiresUniqueMerchantAndAttempt(t *testing.T) {
	db, a := captureFixture(t)
	ctx := t.Context()
	if _, err := ClaimRefund(ctx, db, a); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_refunds SET dispatch_started=true`); err != nil {
		t.Fatal(err)
	}
	account := "acct_" + a.Store.String()
	check := func(n ProviderNotice) {
		t.Helper()
		err := RequeryNotifiedRefund(ctx, db, n, func(context.Context, p.Merchant) (RefundProvider, error) {
			t.Fatal("ambiguous or unrelated hint resolved a merchant")
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	check(ProviderNotice{Provider: "stripe", Mode: "test", Account: account, Payment: "pi_other", Refund: "re_other"})
	check(ProviderNotice{Provider: "stripe", Mode: "live", Account: account, Payment: "pi_1", Refund: "re_other"})
	check(ProviderNotice{Provider: "stripe", Mode: "test", Account: "different", Payment: "pi_1", Refund: "re_other"})
	// PayPal's refund notice names neither the seller nor the order, so no PayPal
	// notice resolves a refund: the recheck reads those.
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET provider='paypal',provider_order='ORDERA'`); err != nil {
		t.Fatal(err)
	}
	check(ProviderNotice{Provider: "paypal", Mode: "test", Account: account, Payment: "ORDERA"})
}

func TestDisputeRequeryFencesStaleRelease(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	n := ProviderNotice{Provider: "stripe", Mode: "test", Account: "acct_" + r.Store.String(), Payment: "pi_1", Dispute: "dp_one"}
	var decisions map[string]p.DisputeState
	read := func(_ context.Context, a p.Attempt, payment string) (map[string]p.DisputeState, error) {
		if a.Store != r.Store.String() || a.Source != "woo-old:3" || a.Amount.Minor != 1088 || a.Account != n.Account || payment != "pi_1" {
			t.Fatal("not bound to original receipt")
		}
		return decisions, nil
	}
	decisions = map[string]p.DisputeState{"dp_one": p.DisputeOpen}
	if err := RequeryNotifiedDisputes(ctx, db, n, read); err != nil {
		t.Fatal(err)
	}
	got := RequeryNotifiedDisputes(ctx, db, n, func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
		if _, err := db.Exec(ctx, `SELECT FROM commerce.payment_captures WHERE id=$1 FOR UPDATE NOWAIT`, r.Receipt); err != nil {
			t.Fatal(err)
		}
		decisions["dp_two"] = p.DisputeLost
		if err := RequeryNotifiedDisputes(ctx, db, n, read); err != nil {
			t.Fatal(err)
		}
		return map[string]p.DisputeState{"dp_one": p.DisputeCleared, "dp_two": p.DisputeCleared}, nil
	})
	if !errors.Is(got, p.ErrUnknown) {
		t.Fatalf("stale decision: %v", got)
	}
	decisions = map[string]p.DisputeState{"dp_one": p.DisputeCleared}
	if err := RequeryNotifiedDisputes(ctx, db, n, read); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("omitted second dispute: %v", err)
	}
	var intact bool
	if err := db.QueryRow(ctx, `SELECT disputes='{"dp_one":"open","dp_two":"lost"}'::jsonb AND captured_minor=1088 FROM commerce.payment_capture_history WHERE id=$1`, r.Receipt).Scan(&intact); err != nil || !intact {
		t.Fatalf("changed held capture: %v", err)
	}
	if _, err := ClaimRefund(ctx, db, r); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("admitted refund on disputed receipt: %v", err)
	}
	decisions["dp_two"] = p.DisputeCleared
	if err := RequeryNotifiedDisputes(ctx, db, n, read); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatalf("failed to admit after final release: %v", err)
	}
	decisions["dp_two"] = p.DisputeOpen
	if err := RequeryNotifiedDisputes(ctx, db, n, read); err != nil {
		t.Fatal(err)
	}
	seedDispatchGrant(t, db, r)
	if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, func(context.Context, p.Merchant) (RefundProvider, error) { return &lostRefund{}, nil }); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("new dispute did not fence original claim: %v", err)
	}
	n.Dispute = "du_missing"
	if err := RequeryNotifiedDisputes(ctx, db, n, read); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("missing notified dispute: %v", err)
	}
	n.Account = "acct_foreign"
	if err := RequeryNotifiedDisputes(ctx, db, n, func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
		t.Fatal("foreign merchant resolved")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
}
