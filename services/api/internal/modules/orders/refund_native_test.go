package orders

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// shipped is a paid order of two shirts with a courier charge: 40.00 + 7.60 tax, 4.99 + 0.95 tax, 53.54 in all.
func (s *shop) shippedOrder() (id, line int64) {
	s.t.Helper()
	shipping := []ManualShippingLine{{MethodTitle: "Courier", Amount: "4.99", Tax: "0.95"}}
	out, err := s.svc.SaveManual(s.t.Context(), s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "pending", Billing: german, Shipping: german,
		LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 2}}, ShippingLines: &shipping}})
	if err != nil || out.Status != "saved" {
		s.t.Fatalf("order: %+v %v", out, err)
	}
	o := s.order(out.ID)
	if o.Total != "53.54" {
		s.t.Fatalf("order total: %s", o.Total)
	}
	return out.ID, o.LineItems[0].ID
}

func TestRefundsAccumulateToPaidAndRestockOnce(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id, line := s.shippedOrder()
	key := func() string { return strings.ReplaceAll(uuid.NewString(), "-", "") }
	movements := func() int {
		return s.count(`SELECT count(*) FROM commerce.stock_movements WHERE reference_kind='order' AND reference_id=$1 AND reason='order_refunded'`, ref(id))
	}

	// Nothing was paid, so nothing can be refunded.
	_, err := s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "5.00", IdempotencyKey: key()})
	refused(t, err, 409, "not_refundable")
	s.paid(id)

	// One shirt back, into stock.
	first := RefundInput{Amount: "23.80", Reason: "Too small", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: true, IdempotencyKey: key()}
	o, err := s.svc.Refund(ctx, s.actor, id, first)
	if err != nil || o.TotalRefunded != "23.80" || o.Status != "processing" || len(o.Refunds) != 1 || o.Refunds[0].Amount != "23.80" || o.Refunds[0].Reason != "Too small" ||
		o.Refunds[0].RefundedPayment || o.LineItems[0].RefundedQuantity != 1 || o.LineItems[0].PendingQuantity != 1 {
		t.Fatalf("first refund: %+v %v", o, err)
	}
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND funds_state='partially_refunded' AND refunded_total=23.8`, id); n != 1 {
		t.Fatal("the order is not partially refunded")
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_refunds WHERE order_id=$1 AND kind='manual' AND ledger_refund_id IS NULL AND amount=23.8 AND tax_amount=3.8 AND restocked
		AND EXISTS(SELECT FROM commerce.order_refund_allocations a WHERE a.refund_id=order_refunds.id AND a.quantity=1 AND a.net=20 AND a.tax=3.8)`, id); n != 1 {
		t.Fatal("the refund does not record its line's share")
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_line_sales WHERE id=$1 AND refunded_qty=1 AND refunded_net=20 AND refunded_tax=3.8 AND deducted_qty=1`, line); n != 1 {
		t.Fatal("the line does not carry what was refunded and restocked")
	}
	if got := s.balance(s.shirt, 12); got != 7 || movements() != 1 {
		t.Fatalf("stock after the restock: %d (%d movements)", got, movements())
	}
	if n := s.count(`SELECT count(*) FROM commerce.stock_movements WHERE reference_id=$1 AND reason='order_refunded' AND delta=1 AND before_balance=6 AND after_balance=7`, ref(id)); n != 1 {
		t.Fatal("the stock ledger does not record the restock")
	}

	// The same request again changes nothing: one refund, one restock.
	if o, err = s.svc.Refund(ctx, s.actor, id, first); err != nil || o.TotalRefunded != "23.80" || len(o.Refunds) != 1 || s.balance(s.shirt, 12) != 7 || movements() != 1 {
		t.Fatalf("repeated refund: %+v %v, stock %d", o.Refunds, err, s.balance(s.shirt, 12))
	}

	// What the order cannot give back is refused, and nothing is written.
	for name, tc := range map[string]struct {
		in   RefundInput
		want error
	}{
		"more than is left":    {RefundInput{Amount: "29.75"}, ErrRefundTooMuch},
		"nothing":              {RefundInput{Amount: "0.00"}, ErrNothingRefund},
		"more units than left": {RefundInput{Amount: "5.00", Items: []RefundLine{{ID: line, Quantity: 2}}}, ErrTooManyRefunds},
		"another order's line": {RefundInput{Amount: "5.00", Items: []RefundLine{{ID: line + 100000, Quantity: 1}}}, ErrUnknownItem},
		"a line named twice":   {RefundInput{Amount: "5.00", Items: []RefundLine{{ID: line, Quantity: 1}, {ID: line, Quantity: 1}}}, ErrUnknownItem},
	} {
		tc.in.IdempotencyKey = key()
		if _, err := s.svc.Refund(ctx, s.actor, id, tc.in); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err = s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "1.005", IdempotencyKey: key()})
	refused(t, err, 422, "refund_amount_invalid")
	// The store took this money itself: there is no provider to send it back through.
	_, err = s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "5.00", RefundPayment: true, IdempotencyKey: key()})
	refused(t, err, 422, "gateway_refund_unavailable")
	if o = s.order(id); o.TotalRefunded != "23.80" || len(o.Refunds) != 1 {
		t.Fatalf("a refused refund was written: %+v", o.Refunds)
	}

	// An amount with no items (a goodwill refund) moves money only.
	if o, err = s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "5.00", Restock: true, IdempotencyKey: key()}); err != nil || o.TotalRefunded != "28.80" || s.balance(s.shirt, 12) != 7 {
		t.Fatalf("goodwill refund: %s %v", o.TotalRefunded, err)
	}

	// The rest: the other shirt and the delivery, scaled to what is left (24.74 of 29.74), not restocked.
	rest := RefundInput{Amount: "24.74", Items: []RefundLine{{ID: line, Quantity: 1}}, RefundShipping: true, IdempotencyKey: key()}
	if o, err = s.svc.Refund(ctx, s.actor, id, rest); err != nil || o.TotalRefunded != "53.54" || len(o.Refunds) != 3 || o.LineItems[0].RefundedQuantity != 2 || o.LineItems[0].PendingQuantity != 0 {
		t.Fatalf("last refund: %+v %v", o, err)
	}
	if o.ShippingLines[0].RefundedTotal == "0.00" || o.ShippingLines[0].RefundedTax == "0.00" {
		t.Fatalf("the delivery's refund is not on its line: %+v", o.ShippingLines[0])
	}
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND funds_state='refunded' AND refunded_total=total_amount`, id); n != 1 {
		t.Fatal("refunds that add up to what was paid do not leave the order refunded")
	}
	if s.balance(s.shirt, 12) != 7 || movements() != 1 {
		t.Fatalf("a refund without restock moved stock: %d", s.balance(s.shirt, 12))
	}
	// Everything is back with the buyer.
	_, err = s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "0.01", IdempotencyKey: key()})
	refused(t, err, 409, "not_refundable")
	if got := s.audit.actions(); got[len(got)-1] != "order.refund" || s.audit.errs[len(got)-1] == nil {
		t.Fatalf("the refused refund was not audited: %v", got)
	}
}

// ledger stands in for the payment ledger: the interface this module refunds provider payments through.
type ledger struct {
	t     *testing.T
	shop  *shop
	calls []LedgerRefund
	err   error
}

func (l *ledger) Refund(ctx context.Context, r LedgerRefund) (LedgerRefundResult, error) {
	l.calls = append(l.calls, r)
	// The ledger is called with no transaction open on the order: its row can be locked from elsewhere.
	if _, err := l.shop.db.Exec(ctx, `SELECT 1 FROM commerce.orders WHERE id=$1 FOR UPDATE NOWAIT`, r.OrderID); err != nil {
		l.t.Errorf("the order is locked while the ledger is called: %v", err)
	}
	if l.err != nil {
		return LedgerRefundResult{}, l.err
	}
	return LedgerRefundResult{State: "pending", AmountMinor: r.AmountMinor}, nil
}

func TestProviderRefundGoesThroughThePaymentLedger(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id, line := s.shippedOrder()
	checkout := uuid.New()
	s.exec(`UPDATE commerce.orders SET funds_state='captured', order_state='processing', payment_method='card', provider_reference='pay_123', checkout_id=$2, paid_at=now() WHERE id=$1`, id, checkout)
	in := RefundInput{Amount: "23.80", Reason: "Too small", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: true, RefundPayment: true, IdempotencyKey: "refund-key-000000001"}

	// Without a ledger the refund is refused, not recorded as if money had moved.
	_, err := s.svc.Refund(ctx, s.actor, id, in)
	refused(t, err, 503, "payment_ledger_unavailable")
	if ops, err := s.svc.Operations(ctx, s.actor.StoreID, id); err != nil || ops.GatewayRefundAvailable {
		t.Fatalf("a provider refund is offered without a ledger: %v", err)
	}

	l := &ledger{t: t, shop: s}
	svc := New(Deps{DB: s.db, Audit: s.audit, Ledger: l})
	if ops, err := svc.Operations(ctx, s.actor.StoreID, id); err != nil || !ops.GatewayRefundAvailable {
		t.Fatalf("a provider refund is not offered: %v", err)
	}
	receipts := func() int {
		return s.count(`SELECT count(*) FROM commerce.order_operation_receipts WHERE order_id=$1`, id)
	}
	version, before := s.version(id), receipts()
	o, err := svc.Refund(ctx, s.actor, id, in)
	if err != nil || len(l.calls) != 1 {
		t.Fatalf("refund: %v, %d ledger calls", err, len(l.calls))
	}
	got := l.calls[0]
	if got.Store != s.actor.StoreID || got.Actor != s.actor.UserID || got.Command != commandKey("order.refund", id, in.IdempotencyKey) || got.OrderID != id || got.CheckoutID != checkout ||
		got.PaymentReference != "pay_123" || got.Currency != "EUR" || got.AmountMinor != 2380 || got.Reason != "Too small" || got.External || len(got.Shipping) != 0 || got.OrderVersion < 1 {
		t.Fatalf("ledger refund: %+v", got)
	}
	tax := int64(0)
	for _, v := range got.Lines[0].TaxMinor {
		tax += v
	}
	if len(got.Lines) != 1 || got.Lines[0].LineID != line || got.Lines[0].Quantity != 1 || got.Lines[0].NetMinor != 2000 || tax != 380 {
		t.Fatalf("ledger refund lines: %+v", got.Lines)
	}
	// The money is the ledger's to record: the order's totals, refunds and version wait for its confirmation,
	// and no receipt stands in the way of the projection under the ledger's command.
	if o.TotalRefunded != "0.00" || len(o.Refunds) != 0 || s.version(id) != version {
		t.Fatalf("the order was changed ahead of the ledger: refunded %s, %d refunds", o.TotalRefunded, len(o.Refunds))
	}
	if n := receipts(); n != before+1 {
		t.Fatalf("the refund request left %d receipts", n-before)
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_operation_receipts WHERE intent_key=$1`, got.Command); n != 0 {
		t.Fatal("a receipt was written under the ledger's command")
	}
	notes := func() int {
		return s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND body LIKE 'Refund of 23.80 EUR sent to the payment provider.%'`, id)
	}
	if notes() != 1 || s.balance(s.shirt, 12) != 6 {
		t.Fatalf("after the request: %d notes, stock %d", notes(), s.balance(s.shirt, 12))
	}

	// A retry reaches the ledger under the same command (it answers its first result) and restocks nothing more.
	if _, err = svc.Refund(ctx, s.actor, id, in); err != nil || len(l.calls) != 2 || l.calls[1].Command != got.Command || notes() != 1 || s.balance(s.shirt, 12) != 6 {
		t.Fatalf("retry: %v, %d calls, %d notes, stock %d", err, len(l.calls), notes(), s.balance(s.shirt, 12))
	}

	// A refund the merchant made at the provider is recorded, not sent; the delivery goes with it.
	external := RefundInput{Amount: "5.94", RefundShipping: true, IdempotencyKey: "refund-key-000000002"}
	if _, err = svc.Refund(ctx, s.actor, id, external); err != nil || !l.calls[2].External || len(l.calls[2].Shipping) != 1 || l.calls[2].Shipping[0].NetMinor != 499 || l.calls[2].Command == got.Command {
		t.Fatalf("external refund: %v %+v", err, l.calls[2])
	}

	var shippingTax int64
	for _, n := range l.calls[2].Shipping[0].TaxMinor {
		shippingTax += n
	}
	if shippingTax != 95 {
		t.Fatalf("shipping tax: %d", shippingTax)
	}

	// The ledger's refusal and its silence are told apart; neither writes anything.
	l.err = ErrLedgerConflict
	other := RefundInput{Amount: "1.00", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: true, RefundPayment: true, IdempotencyKey: "refund-key-000000003"}
	_, err = svc.Refund(ctx, s.actor, id, other)
	refused(t, err, 409, "refund_conflict")
	l.err = errors.New("provider timeout")
	_, err = svc.Refund(ctx, s.actor, id, other)
	refused(t, err, 503, "refund_unconfirmed")
	if s.balance(s.shirt, 12) != 6 || s.count(`SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND body LIKE 'Refund of 1.00%'`, id) != 0 {
		t.Fatal("a refund the ledger did not take was written")
	}
	// Validation happens before the ledger is asked.
	calls := len(l.calls)
	if _, err = svc.Refund(ctx, s.actor, id, RefundInput{Amount: "99.00", RefundPayment: true, IdempotencyKey: "refund-key-000000004"}); !errors.Is(err, ErrRefundTooMuch) || len(l.calls) != calls {
		t.Fatalf("an invalid refund reached the ledger: %v", err)
	}

	// Once the ledger confirms, its projection is what the order reads: the refund, its units and the money.
	s.exec(`WITH r AS (INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,kind,reason,amount,tax_amount,refund_shipping,restocked)
        VALUES($1,$2,'provider','Too small',23.8,3.8,false,false) RETURNING id)
        INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) SELECT $1,id,$3,1,20,3.8 FROM r`, id, got.Command, line)
	s.exec(`UPDATE commerce.orders SET refunded_total=23.8, funds_state='partially_refunded', version=version+1 WHERE id=$1`, id)
	if o = s.order(id); o.TotalRefunded != "23.80" || len(o.Refunds) != 1 || !o.Refunds[0].RefundedPayment || o.LineItems[0].RefundedQuantity != 1 || o.LineItems[0].PendingQuantity != 1 {
		t.Fatalf("the ledger's refund as the order reads it: %+v %+v", o.Refunds, o.LineItems[0])
	}
	// A retry after projection must send the original version and allocation.
	l.err = nil
	if _, err := svc.Refund(ctx, s.actor, id, in); err != nil || l.calls[len(l.calls)-1].OrderVersion != got.OrderVersion {
		t.Fatalf("replayed projected refund: %v", err)
	}
	changed := in
	changed.Amount = "1.00"
	_, err = svc.Refund(ctx, s.actor, id, changed)
	refused(t, err, 409, "idempotency_conflict")
	// Those units cannot be refunded again.
	l.err = nil
	_, err = svc.Refund(ctx, s.actor, id, RefundInput{Amount: "1.00", Items: []RefundLine{{ID: line, Quantity: 2}}, RefundPayment: true, IdempotencyKey: "refund-key-000000005"})
	if !errors.Is(err, ErrTooManyRefunds) {
		t.Fatalf("units the ledger refunded can be refunded again: %v", err)
	}
}
