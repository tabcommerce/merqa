package paymentledger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	"tabcommerce.io/api/internal/modules/purchases"
	ledger "tabcommerce.io/domain/payments"
	provider "tabcommerce.io/platform/payments"
)

func (r *purchaseRig) check(query string, args ...any) {
	r.t.Helper()
	var ok bool
	if err := r.db.QueryRow(r.t.Context(), query, args...).Scan(&ok); err != nil || !ok {
		r.t.Fatalf("purchase invariant %s %v: %v", query, args, err)
	}
}

func (r *purchaseRig) version() int64 {
	var version int64
	if err := r.db.QueryRow(r.t.Context(), "SELECT version FROM commerce.purchase_contracts WHERE id=$1", r.contract).Scan(&version); err != nil {
		r.t.Fatal(err)
	}
	return version
}

func pendingRenewal(t *testing.T) *purchaseRig {
	r := newPurchaseRig(t, false)
	r.enroll()
	r.schedule(2)
	return r
}

func (r *purchaseRig) dispatch() error { return r.d.dispatchRenewal(r.t.Context(), r.pub, r.row) }

// Reconstruct the worker from its dependencies. No shopper authority or
// in-memory record of the interrupted command survives.
func (r *purchaseRig) recoverStep() error {
	d := CheckoutDriver{DB: r.db, Provider: PurchaseProviderAuthority(r.db, r.resolve, ""), Native: r.d.Native, servicing: true}
	_, err := d.Step(r.t.Context(), CheckoutKey{r.store, r.a.Checkout, 1, 1})
	return err
}

func (r *purchaseRig) settle() {
	r.t.Helper()
	for range 2 {
		if err := r.recoverStep(); err != nil {
			r.t.Fatal("reconcile", err)
		}
	}
	r.check(`SELECT y.status='paid' AND x.status='captured' AND c.captured_minor=799 AND c.payment_reference=x.provider_ref
 FROM commerce.purchase_cycles y JOIN commerce.purchase_attempts x USING(contract_id,cycle)
 JOIN commerce.payment_captures c USING(checkout_id) WHERE y.cycle=2`)
	if r.fixture.created != 2 || r.fixture.confirmed != 2 {
		r.t.Fatal("duplicate charge", r.fixture.created, r.fixture.confirmed)
	}
}

func TestPurchaseActivationExceptions(t *testing.T) {
	for _, reason := range []string{"payment_declined", "card_unavailable", "stock_shortfall"} {
		t.Run(reason, func(t *testing.T) {
			r := newPurchaseRig(t, false)
			f := r.fixture
			f.declineFirst, f.unbound, f.shortfall = reason == "payment_declined", reason == "card_unavailable", reason == "stock_shortfall"
			r.enroll()
			r.check(`SELECT c.status='paused' AND c.block_reason=$1 AND y.block_reason=$1 AND
 EXISTS(SELECT FROM commerce.purchase_events WHERE kind='attention' AND reason=$1)
 FROM commerce.purchase_contracts c JOIN commerce.purchase_cycles y ON y.contract_id=c.id`, reason)
			if f.declineFirst {
				r.check("SELECT NOT EXISTS(SELECT FROM commerce.payment_captures) AND status='failed' FROM commerce.purchase_cycles")
			} else {
				r.check("SELECT status='paid' AND (SELECT sum(captured_minor) FROM commerce.payment_captures)=799 FROM commerce.purchase_cycles")
			}
			if f.unbound {
				r.check("SELECT method_ref IS NULL FROM commerce.recurring_bindings")
			}
			_ = r.d.AdmitCheckout(t.Context(), r.a)
			if err := r.recoverStep(); err != nil {
				t.Fatal(err)
			}
			if f.created != 1 || f.confirmed != 1 {
				t.Fatal("replayed first charge")
			}
		})
	}
}

func TestPurchaseReplacementInvalidatesNotice(t *testing.T) {
	r := newPurchaseRig(t, false)
	r.enroll()
	rev := r.version()
	r.exec("UPDATE commerce.purchase_contracts SET next_due_at=now()+interval '72 hours'")
	r.exec(`INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,notice_quote,notice_at,notice_receipt)
 SELECT id,2,next_due_at,version,authorization_version,'notified',$1,now(),'receipt' FROM commerce.purchase_contracts`, r.quote)
	in := ledger.ReplaceCardRequest{Contract: r.contract, CustomerID: 11, Version: rev, Method: "pm_new", Issued: time.Now().Unix(), Admission: ledger.CheckoutAdmission{Request: uuid.New()}}
	replace := func() error { return ReplaceCard(t.Context(), r.db, r.store, in, r.resolve) }
	r.fixture.setupStatus = "requires_action"
	if replace() == nil {
		t.Fatal("unverified card accepted")
	}
	r.check("SELECT method_ref='pm_first' AND setup_ref IS NULL FROM commerce.recurring_bindings")
	r.fixture.setupStatus = "succeeded"
	if err := replace(); err != nil {
		t.Fatal(err)
	}
	if replace() == nil {
		t.Fatal("stale authorization replayed")
	}
	r.check(`SELECT b.method_ref='pm_new' AND b.setup_ref='seti_one' AND y.status='skipped' AND y.block_reason='card_updated'
 AND c.status='paused' AND c.block_reason='choose_new_date'
 FROM commerce.purchase_contracts c JOIN commerce.purchase_cycles y ON y.contract_id=c.id
 JOIN commerce.recurring_bindings b ON b.contract_id=c.id WHERE y.cycle=2`)
}

func (r *purchaseRig) cancel() {
	if err := purchases.New(r.db).Stop(r.t.Context(), uuid.New(), r.contract, r.version(), "cancel", "stop deliveries"); err != nil {
		r.t.Fatal(err)
	}
}

func (r *purchaseRig) stopCharging() {
	if err := purchases.New(r.db).Configure(r.t.Context(), purchases.Switches{Enrolling: true, Notices: true}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *purchaseRig) rotate(account, mode string) {
	r.exec("UPDATE commerce.payment_grants SET checkout_selection='disabled'")
	merchant := r.merchant
	merchant.Generation, merchant.Account, merchant.Mode = 4, account, mode
	r.selectGrant(merchant, "rk_"+mode+"_rotated")
}

func TestPurchaseFenceBeforeConfirmation(t *testing.T) {
	for _, name := range []string{"cancel", "stop_charging", "generation", "merchant", "mode", "revoked", "authorization"} {
		t.Run(name, func(t *testing.T) {
			r := pendingRenewal(t)
			r.fixture.beforeConfirm = func() {
				switch name {
				case "cancel":
					r.cancel()
				case "stop_charging":
					r.stopCharging()
				case "generation":
					r.rotate("acct_one", "test")
				case "merchant":
					r.rotate("acct_two", "test")
				case "mode":
					r.rotate("acct_one", "live")
				case "revoked":
					if err := r.grants.Revoke(t.Context(), r.merchant); err != nil {
						t.Fatal(err)
					}
				case "authorization":
					r.exec("UPDATE commerce.recurring_authorizations SET revoked_at=now()")
				}
			}
			if err := r.dispatch(); err != nil {
				t.Fatal(err)
			}
			if r.fixture.beforeConfirm != nil || !r.fixture.cancelled {
				t.Fatal("original intent still open")
			}
			if name == "stop_charging" {
				r.check("SELECT status='blocked' AND block_reason='charging_stopped' FROM commerce.purchase_cycles WHERE cycle=2")
				r.restartCharging()
			}
			for range 2 {
				_ = r.dispatch()
			}
			r.check(`SELECT admitted_at IS NULL AND NOT EXISTS(SELECT FROM commerce.purchase_attempts WHERE cycle=2)
 AND (SELECT count(*) FROM commerce.payment_captures)=1 FROM commerce.purchase_cycles WHERE cycle=2`)
			if r.fixture.confirmed != 1 || r.fixture.created != 2 {
				t.Fatal("stale renewal sent", r.fixture.confirmed, r.fixture.created)
			}
		})
	}
}

func TestPurchaseFenceAfterAdmission(t *testing.T) {
	for _, name := range []string{"cancel", "stop_charging", "stop_before_settlement", "rotation", "authorization"} {
		t.Run(name, func(t *testing.T) {
			r := pendingRenewal(t)
			r.fixture.afterAdmission = func() {
				r.check("SELECT status='admitted' AND admitted_at IS NOT NULL FROM commerce.purchase_cycles WHERE cycle=2")
				switch name {
				case "cancel":
					r.cancel()
				case "stop_charging":
					r.stopCharging()
				case "rotation":
					r.rotate("acct_two", "test")
				case "authorization":
					r.exec("UPDATE commerce.recurring_authorizations SET revoked_at=now()")
				}
			}
			if r.dispatch() == nil || r.fixture.afterAdmission != nil {
				t.Fatal("expected interrupted confirmation")
			}
			r.check("SELECT status='processing' AND admitted_at IS NOT NULL FROM commerce.purchase_cycles WHERE cycle=2")
			if name == "rotation" {
				resolve := r.resolve
				r.resolve = func(ctx context.Context, m provider.Merchant) (CheckoutProvider, error) {
					if m.Generation != 3 || m.Account != "acct_one" || m.Mode != "test" || m.Source != "original" {
						t.Fatal("misdirected lookup", m)
					}
					return resolve(ctx, m)
				}
			}
			if name == "stop_before_settlement" {
				if err := r.recoverStep(); err != nil {
					t.Fatal(err)
				}
				r.check("SELECT status='processing' AND block_reason='settlement_pending' FROM commerce.purchase_cycles WHERE cycle=2")
				r.stopCharging()
			}
			r.settle()
			if name == "cancel" {
				r.check("SELECT status='cancelled' AND next_due_at IS NULL FROM commerce.purchase_contracts")
			}
			if name == "stop_charging" || name == "stop_before_settlement" {
				r.check("SELECT NOT charging FROM commerce.purchase_settings")
				r.cancel()
			}
		})
	}
}

func TestPurchaseAuthenticationTimeout(t *testing.T) {
	r := pendingRenewal(t)
	r.fixture.challenge = true
	if err := r.dispatch(); err != nil {
		t.Fatal(err)
	}
	r.check("SELECT status='processing' AND block_reason='authentication_required' AND next_check_at=admitted_at+interval '7 days' FROM commerce.purchase_cycles WHERE cycle=2")
	r.exec("UPDATE commerce.purchase_cycles SET next_check_at=now() WHERE cycle=2")
	for range 2 {
		if err := ledgerdb.New(r.db).EscalatePurchasePayments(t.Context()); err != nil {
			t.Fatal(err)
		}
		_ = r.dispatch()
	}
	r.check("SELECT status='paused' AND block_reason='authentication_expired' AND (SELECT count(*) FROM commerce.purchase_events WHERE reason='authentication_expired')=1 FROM commerce.purchase_contracts")
	if r.fixture.confirmed != 2 {
		t.Fatal("reconfirmed after timeout")
	}
}

func TestPurchaseRecoveryAfterLostStockAndChargeReplies(t *testing.T) {
	r := pendingRenewal(t)
	n := &nativeOrderStandIn{t: t, order: r.order, lose: map[ledger.Operation]bool{ledger.Prepare: true, ledger.SettlePaid: true}}
	r.d.Native = n.call
	if err := r.dispatch(); err != errNativeReplyLost {
		t.Fatalf("expected lost preparation reply: %v", err)
	}
	if r.fixture.confirmed != 1 {
		t.Fatal("charged without preparation receipt")
	}
	if err := r.dispatch(); err == nil || r.fixture.confirmed != 2 {
		t.Fatalf("expected lost confirmation: %v", err)
	}
	if err := r.recoverStep(); err != nil {
		t.Fatal(err)
	}
	if err := r.recoverStep(); err != errNativeReplyLost {
		t.Fatalf("expected lost settlement reply: %v", err)
	}
	r.settle()
	for range 2 {
		if err := r.dispatch(); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.ops) != 2 || n.ops[0] != ledger.Prepare || n.ops[1] != ledger.SettlePaid {
		t.Fatal("duplicate writes", n.ops)
	}
	r.check(`SELECT count(*)=2 FROM commerce.checkout_commands WHERE checkout_id=$1 AND state='completed' AND woo_receipt IS NOT NULL`, r.a.Checkout)
}

func TestPurchaseLateCaptureNeedsReplenishment(t *testing.T) {
	r := pendingRenewal(t)
	if r.dispatch() == nil {
		t.Fatal("expected lost confirmation")
	}
	r.fixture.shortfall = true
	r.settle()
	r.check(`SELECT status='paused' AND block_reason='stock_shortfall' FROM commerce.purchase_contracts`)
	r.check(`SELECT eligibility<>'eligible' AND stock='stock_shortfall' AND projection='pending' FROM commerce.checkout_attempts WHERE checkout_id=$1`, r.a.Checkout)
	ctx := t.Context()
	req := ResolutionRequest{Store: r.store, Actor: uuid.New(), Command: uuid.New(), Operation: ledger.Replenish, Reason: "Replacement inventory counted"}
	if err := r.db.QueryRow(ctx, `SELECT c.id,a.version,c.order_version,c.woo_hold_reasons FROM commerce.payment_captures c JOIN commerce.checkout_attempts a USING(checkout_id,attempt_id,quote_revision) WHERE c.checkout_id=$1`, r.a.Checkout).Scan(&req.Receipt, &req.ExpectedVersion, &req.NativeVersion, &req.Holds); err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimResolution(ctx, r.db, req); err != nil {
		t.Fatal(err)
	}
	writes := 0
	replenish := func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		if j.Reference != "pi_2" || j.NativeOrder != r.order || j.Review.Receipt != req.Receipt.String() {
			t.Fatal("wrong receipt")
		}
		writes++
		return CheckoutObservation{Command: j.Work.Command.ID, Order: r.order, Version: j.NativeVersion + 1, Native: &ledger.Native{Stock: ledger.Deducted, Woo: ledger.Paid, PaidMarker: true}}, nil
	}
	if err := projectResolution(ctx, r.db, replenish, r.store, req.Command); err != nil {
		t.Fatal(err)
	}
	if got, err := ClaimResolution(ctx, r.db, req); err != nil || got.State != "completed" || writes != 1 {
		t.Fatal("replenishment replay", got, err, writes)
	}
	r.check("SELECT eligibility='eligible' AND stock='deducted' FROM commerce.checkout_attempts WHERE checkout_id=$1", r.a.Checkout)
	r.check("SELECT status='paid' FROM commerce.purchase_cycles WHERE cycle=2")
}

func TestPurchaseRefundReplayAfterShutdown(t *testing.T) {
	r := pendingRenewal(t)
	if r.dispatch() == nil {
		t.Fatal("expected lost confirmation")
	}
	r.stopCharging()
	r.settle()
	ctx := t.Context()
	account := &refundAccount{merchant: r.merchant, payment: "pi_2", balance: 799, posted: map[string]provider.RefundObservation{}}
	resolve := func(context.Context, provider.Merchant) (RefundProvider, error) { return account, nil }
	req := RefundRequest{Store: r.store, Actor: uuid.New(), Currency: "USD"}
	if err := r.db.QueryRow(ctx, "SELECT id FROM commerce.payment_captures WHERE checkout_id=$1", r.a.Checkout).Scan(&req.Receipt); err != nil {
		t.Fatal(err)
	}
	for i, net := range []int64{300, 499} {
		req.Command = uuid.New()
		req.Lines = map[string]Allocation{productKey(r.order): {Quantity: int64(i), Net: net}}
		for range 2 {
			if _, err := ClaimRefund(ctx, r.db, req); err != nil {
				t.Fatal("claim", err)
			}
			if err := DispatchRefund(ctx, r.db, r.store, req.Receipt, req.Command, resolve); err != nil {
				t.Fatal("dispatch", err)
			}
			if err := ProjectRefund(ctx, r.db, req.Receipt, req.Command, account.posted[req.Command.String()].Reference, r.order, int64(90+i)); err != nil {
				t.Fatal("projection", err)
			}
		}
		r.check("SELECT status='paid' FROM commerce.purchase_cycles WHERE cycle=2")
		if i == 0 && account.balance != 499 {
			t.Fatal("partial refund replay", account.balance)
		}
	}
	if len(account.posted) != 2 || account.balance != 0 {
		t.Fatal("unbalanced refunds", account.balance)
	}
	r.check("SELECT count(*)=2 AND sum(amount_minor)=799 FROM commerce.payment_refunds WHERE receipt_id=$1 AND state='projected'", req.Receipt)
	_ = r.dispatch()
	if r.fixture.confirmed != 2 {
		t.Fatal("refunded cycle charged again")
	}
	r.cancel()
}

func TestPurchaseRevocationDuringReconciliation(t *testing.T) {
	r := pendingRenewal(t)
	if r.dispatch() == nil {
		t.Fatal("expected lost confirmation")
	}
	r.rotate("acct_two", "test")
	if err := r.grants.Revoke(t.Context(), r.merchant); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.recoverStep(); !errors.Is(err, provider.ErrUnauthorized) {
			t.Fatal("resolved revoked account", err)
		}
	}
	r.exec("UPDATE commerce.purchase_cycles SET next_check_at=now() WHERE cycle=2")
	if err := ledgerdb.New(r.db).EscalatePurchasePayments(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.check(`SELECT y.status='processing' AND y.block_reason='payment_delayed' AND a.provider_ref='pi_2'
 AND EXISTS(SELECT FROM commerce.purchase_events WHERE reason='payment_delayed' AND cycle=2 AND kind='attention')
 AND NOT EXISTS(SELECT FROM commerce.payment_captures WHERE checkout_id=y.checkout_id)
 FROM commerce.purchase_cycles y JOIN commerce.purchase_attempts a USING(contract_id,cycle) WHERE cycle=2`)
	if r.fixture.confirmed != 2 || r.fixture.created != 2 {
		t.Fatal("retried through another account")
	}
}

// Advance only the outstanding lease deadline, in both copies of the
// checkpoint. The original command ID and all evidence stay unchanged.
func (r *purchaseRig) expireLease(op ledger.Operation) {
	r.t.Helper()
	r.check(`WITH expired AS (
 UPDATE commerce.checkout_commands SET lease_until=now()-interval '1 second'
 WHERE checkout_id=$1 AND operation=$2 AND state='claimed' AND lease_until>now()
 RETURNING checkout_id,command_id,lease_until
 ), checkpoint AS (
 UPDATE commerce.checkout_attempts AS a SET ledger_checkpoint=jsonb_set(a.ledger_checkpoint,'{Work,Until}',to_jsonb(e.lease_until))
 FROM expired e WHERE a.checkout_id=e.checkout_id AND a.ledger_checkpoint#>>'{Work,Command,ID}'=e.command_id::text RETURNING a.checkout_id
 ) SELECT count(*)=1 FROM checkpoint`, r.a.Checkout, string(op))
}

func TestPurchaseInterruptedClaimsSurviveRestart(t *testing.T) {
	r := pendingRenewal(t)
	n := &nativeOrderStandIn{t: t, order: r.order}
	// Cancel the worker after each authority accepts the command but before
	// it can commit either a success or an uncertain response.
	interrupt := func(op ledger.Operation) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		d := r.d
		d.Native = n.call
		if op == ledger.Charge {
			r.fixture.afterAdmission = cancel
		} else {
			d.Native = func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
				out, err := n.call(ctx, j)
				if j.Work.Action == op {
					cancel()
				}
				return out, err
			}
		}
		if err := d.dispatchRenewal(ctx, r.pub, r.row); err == nil || ctx.Err() == nil {
			t.Fatal("worker was not interrupted", op, err)
		}
		_ = r.dispatch()
		r.expireLease(op)
	}
	r.d.Native = n.call
	interrupt(ledger.Prepare)
	interrupt(ledger.Charge)
	r.cancel()
	r.check("SELECT status='admitted' FROM commerce.purchase_cycles WHERE cycle=2")
	interrupt(ledger.SettlePaid)
	r.settle()
	r.check("SELECT status='cancelled' AND next_due_at IS NULL FROM commerce.purchase_contracts")
	if len(n.ops) != 2 || n.ops[0] != ledger.Prepare || n.ops[1] != ledger.SettlePaid {
		t.Fatal("duplicate stock operations", n.ops)
	}
}

func TestPurchaseStaleQueueCannotReserveAfterStop(t *testing.T) {
	for _, name := range []string{"cancelled", "charging_stopped"} {
		t.Run(name, func(t *testing.T) {
			r := pendingRenewal(t)
			if name == "cancelled" {
				r.cancel()
			} else {
				r.stopCharging()
				r.restartCharging()
			}
			for range 2 {
				if err := r.dispatch(); !errors.Is(err, ErrCheckoutConflict) {
					t.Fatalf("stale command accepted: %v", err)
				}
			}
			r.check("SELECT NOT EXISTS(SELECT FROM commerce.checkout_attempts WHERE checkout_id=$1)", r.a.Checkout)
			if r.fixture.created != 1 || r.fixture.confirmed != 1 {
				t.Fatal("stale command created payment")
			}
		})
	}
}
func (r *purchaseRig) restartCharging() {
	sealed, err := r.grants.Key.Public().Seal([]byte(`{"provider":"resend","from":"orders@example.test","api_key":"fixture"}`))
	if err != nil {
		r.t.Fatal(err)
	}
	r.exec(`INSERT INTO notification_settings(sealed_config,revision,verified_revision) VALUES($1,2,2)
 ON CONFLICT(singleton) DO UPDATE SET sealed_config=excluded.sealed_config,revision=2,verified_revision=2`, sealed)
	svc := purchases.New(r.db).WithReadiness(r.grants.Key, func(context.Context) ([]string, error) { return nil, nil })
	if err := svc.Configure(r.t.Context(), purchases.Switches{Enrolling: true, Notices: true, Charging: true}); err != nil {
		r.t.Fatal(err)
	}
}

func TestPurchaseCancellationDuringReservationReleasesStock(t *testing.T) {
	r := pendingRenewal(t)
	native := r.d.Native
	r.d.Native = func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		obs, err := native(ctx, j)
		if j.Work.Action == ledger.Prepare {
			r.cancel()
		}
		return obs, err
	}
	_ = r.dispatch()
	r.check("SELECT NOT EXISTS(SELECT FROM commerce.checkout_commands WHERE checkout_id=$1 AND operation='charge')", r.a.Checkout)
	if err := r.recoverStep(); err != nil {
		t.Fatal(err)
	}
	r.check("SELECT stock='released' AND funds='cancelled' FROM commerce.checkout_attempts WHERE checkout_id=$1", r.a.Checkout)
	if r.fixture.created != 1 || r.fixture.confirmed != 1 {
		t.Fatal("charged after cancellation")
	}
}

func TestPurchaseCancelledBetweenClaimAndProviderPreflight(t *testing.T) {
	r := pendingRenewal(t)
	pay := r.d.Provider
	r.d.Provider = func(ctx context.Context, j CheckoutDispatch) (CheckoutObservation, error) {
		if j.Work.Action == ledger.Charge {
			r.cancel()
		}
		return pay(ctx, j)
	}
	if err := r.dispatch(); err != nil {
		t.Fatal("payment left uncertain", err)
	}
	r.check("SELECT stock='released' AND funds='cancelled' FROM commerce.checkout_attempts WHERE checkout_id=$1", r.a.Checkout)
	r.check("SELECT status='skipped' AND admitted_at IS NULL FROM commerce.purchase_cycles WHERE cycle=2")
	if r.fixture.confirmed != 1 || !r.fixture.cancelled {
		t.Fatal("payment still open after cancellation")
	}
}
