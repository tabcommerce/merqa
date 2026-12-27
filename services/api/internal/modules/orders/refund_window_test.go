package orders

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/api/internal/modules/paymentledger"
	checkoutwire "tabcommerce.io/domain/commerce/pricing/checkout"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest/roletest"
)

// Use the actual payment journal and Jobs projection, with a deterministic
// provider result and a lease controlled by the test.
type refundWindow struct {
	*shop
	id               int64
	capture, command uuid.UUID
}

func capturedOrder(t *testing.T, s *shop, lines ...ManualLine) *refundWindow {
	t.Helper()
	id := s.place(lines...)
	s.paid(id)
	w := &refundWindow{shop: s, id: id, capture: uuid.New()}
	s.exec(`UPDATE commerce.orders SET funds_state='captured',payment_method='card',provider_reference='payment',checkout_id=gen_random_uuid() WHERE id=$1`, id)
	s.exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,
 payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines)
 SELECT $2,'native',o.checkout_id::text,1,1,'stripe','test','account',1,o.provider_reference,o.currency,(100*o.total_amount)::bigint,o.id,o.version,o.price_decimals,
 (SELECT jsonb_object_agg(l.id::text,jsonb_build_object('net',(100*l.total_net)::bigint,'quantity',l.quantity,
 'taxes',jsonb_build_object(l.taxes_by_rate->0->>'rate_id',(100*l.total_tax)::bigint))) FROM commerce.order_lines l WHERE l.order_id=o.id)
 FROM commerce.orders o WHERE o.id=$1`, id, w.capture)
	s.svc = New(Deps{DB: s.db, Audit: s.audit, Ledger: w})
	return w
}

func (w *refundWindow) Refund(ctx context.Context, r LedgerRefund) (LedgerRefundResult, error) {
	w.command = r.Command
	amount := paymentledger.OrderAmount{Minor: r.AmountMinor, Items: map[int64]int64{}, Expected: map[string]paymentledger.Allocation{}}
	for _, l := range r.Lines {
		if l.Quantity > 0 {
			amount.Items[l.LineID] = int64(l.Quantity)
		}
		amount.Expected[ref(l.LineID)] = paymentledger.Allocation{Quantity: int64(l.Quantity), Net: l.NetMinor, Taxes: l.TaxMinor}
	}
	b, err := paymentledger.ClaimRefund(ctx, w.db, paymentledger.RefundRequest{Store: r.Store, Actor: r.Actor, Receipt: w.capture, Command: r.Command, Currency: r.Currency, Manual: r.External, OrderAmount: &amount})
	if err == nil && b.State == "pending" {
		err = paymentledger.ObserveRefund(ctx, w.db, r.Store, w.capture, r.Command, payments.RefundObservation{Reference: "provider-refund", State: payments.RefundSucceeded, Amount: payments.Money{Currency: r.Currency, Minor: r.AmountMinor}})
		b.State = "confirmed"
	}
	if err != nil {
		w.t.Fatal(err)
	}
	return LedgerRefundResult{State: b.State, AmountMinor: b.Amount}, nil
}

func (w *refundWindow) confirm(in RefundInput) {
	w.t.Helper()
	in.IdempotencyKey = uuid.NewString()
	for range 2 {
		if _, err := w.svc.Refund(w.t.Context(), w.actor, w.id, in); err != nil {
			w.t.Fatal(err)
		}
	}
	if w.count("SELECT count(*) FROM commerce.payment_refunds WHERE receipt_id=$1 AND state='confirmed'", w.capture) != 1 || w.count("SELECT count(*) FROM commerce.order_refunds WHERE order_id=$1", w.id) != 0 {
		w.t.Fatal("expected one confirmed, unposted refund")
	}
}

func (w *refundWindow) project(stale bool, beforeAck func()) {
	w.t.Helper()
	ctx := w.t.Context()
	var sql string
	for _, q := range roletest.Queries(w.t, "../../../../jobs/internal/persistence/postgres/sqlc/payment_outbox.sql.go") {
		if q.Name == "ApplyNativeRefund" {
			sql = q.SQL
		}
	}
	// A provider observation does not pin a native version until the first wake.
	unpinned := w.count("SELECT count(*) FROM commerce.payment_refunds WHERE command_id=$1 AND expected_version IS NULL", w.command) == 1
	for attempt := 0; attempt < 2; attempt++ {
		key := uuid.NewString()
		var event uuid.UUID
		var digest string
		w.scan(`UPDATE commerce.payment_outbox SET state='working',job_id=1,due_at=now()+interval '1 minute',wake_hash=sha256(convert_to($2,'UTF8')) WHERE topic='payment.recheck' AND business_key=$1 RETURNING event_id,digest`, []any{"refund:" + w.command.String(), key}, &event, &digest)
		hash := sha256.Sum256([]byte(key))
		var witness checkoutwire.RefundWitness
		var owners []int64
		err := w.db.QueryRow(ctx, sql, event, digest, hash[:]).Scan(&witness, &owners)
		if (stale || unpinned) && attempt == 0 {
			if !errors.Is(err, pgx.ErrNoRows) {
				w.t.Fatalf("expected a version conflict, got %v", err)
			}
			if err := paymentledger.RecheckRefund(ctx, w.db, w.actor.StoreID, event, digest, key, nil, nil); !errors.Is(err, payments.ErrUnknown) {
				w.t.Fatalf("refresh version: %v", err)
			}
			continue
		}
		if err != nil {
			w.t.Fatal(err)
		}
		beforeAck()
		if err := paymentledger.RecheckRefund(ctx, w.db, w.actor.StoreID, event, digest, key, &witness, nil); err != nil {
			w.t.Fatal(err)
		}
		if w.count("SELECT count(*) FROM commerce.payment_refunds WHERE receipt_id=$1 AND state='projected'", w.capture) != 1 {
			w.t.Fatal("refund was not acknowledged")
		}
		return
	}
}

func (w *refundWindow) pending(want ...int) {
	w.t.Helper()
	o := w.order(w.id)
	for i, n := range want {
		line := o.LineItems[i]
		open := 0
		for _, p := range o.FulfillmentLocations {
			for _, l := range p.Lines {
				if l.ItemID == line.ID {
					open += l.Unfulfilled
				}
			}
		}
		if line.PendingQuantity != n || open != n {
			w.t.Errorf("line %d pending %d, warehouse total %d, want %d", line.ID, line.PendingQuantity, open, n)
		}
	}
}

func TestConfirmedRefundPreventsShipment(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		restock, external, projectFirst bool
	}{
		{"online", true, false, false},
		{"online without restock", false, false, false},
		{"external", true, true, false},
		{"project before shipping", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			w := capturedOrder(t, s, ManualLine{ProductID: s.shirt, Quantity: 1})
			line := s.order(w.id).LineItems[0].ID
			w.confirm(RefundInput{Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}, RefundPayment: !tc.external, Restock: tc.restock})
			if s.balance(s.shirt, 12) != 7 {
				t.Fatal("stock changed before posting")
			}
			check := func() { w.pending(0) }
			if tc.projectFirst {
				w.project(false, check)
			}
			check()
			before := s.version(w.id)
			_, err := s.svc.CreateShipment(t.Context(), s.actor, w.id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
			refused(t, err, 422, "quantity_unavailable")
			if s.version(w.id) != before || len(s.order(w.id).Shipments) != 0 {
				t.Fatal("refused shipment changed order")
			}
			if !tc.projectFirst {
				w.project(false, check)
			}
			check()
			balance := int64(7)
			if tc.restock {
				balance++
			}
			if s.balance(s.shirt, 12) != balance || s.order(w.id).TotalRefunded != "23.80" || s.count(`SELECT count(*) FROM commerce.order_line_fulfillment u JOIN commerce.order_lines l ON (l.order_id,l.id)=(u.order_id,u.line_id)
 WHERE l.id=$1 AND u.cancelled_qty=1 AND u.shipped_refund_qty=0 AND l.deducted_qty=$2`, line, 8-balance) != 1 {
				t.Fatal("refund did not cancel exactly one unshipped unit")
			}
		})
	}
}

// Leave one unit unshipped across projection. Debiting it again between
// the order write and the payment acknowledgement would make it disappear.
func TestConfirmedRefundReservesOnlyCancelledUnits(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.mug)
	w := capturedOrder(t, s, ManualLine{ProductID: s.shirt, Quantity: 3}, ManualLine{ProductID: s.mug, Quantity: 1})
	items := s.order(w.id).LineItems
	shirt, mug := items[0].ID, items[1].ID
	in := ShipmentInput{IdempotencyKey: uuid.NewString(), Items: []ShipmentItem{{LineItemID: shirt, Quantity: 1}}}
	first, err := s.svc.CreateShipment(ctx, s.actor, w.id, in)
	if err != nil {
		t.Fatal(err)
	}
	original := first.Shipments[0].ID
	// External refunds reserve an order version immediately.
	w.confirm(RefundInput{Amount: "23.80", Items: []RefundLine{{ID: shirt, Quantity: 1}}, Restock: true})
	w.pending(1, 1)
	replay, err := s.svc.CreateShipment(ctx, s.actor, w.id, in)
	if err != nil || len(replay.Shipments) != 1 || replay.Shipments[0].ID != original {
		t.Fatal("shipment replay", err)
	}
	in.IdempotencyKey = uuid.NewString()
	in.Items[0].Quantity = 3
	_, err = s.svc.UpdateShipment(ctx, s.actor, w.id, original, in)
	refused(t, err, 422, "quantity_unavailable")
	in.Items[0].Quantity = 1
	in.TrackingNumber = "tracking"
	updated, err := s.svc.UpdateShipment(ctx, s.actor, w.id, original, in)
	if err != nil || len(updated.Shipments) != 1 || updated.Shipments[0].ID != original {
		t.Fatal("tracking-only update", err)
	}
	if _, err := s.svc.CreateShipment(ctx, s.actor, w.id, ShipmentInput{Items: []ShipmentItem{{LineItemID: mug, Quantity: 1}}}); err != nil {
		t.Fatal(err)
	}
	check := func() { w.pending(1, 0) }
	check()
	w.project(true, check)
	check()
	if _, err := s.svc.CreateShipment(ctx, s.actor, w.id, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirt, Quantity: 1}}}); err != nil {
		t.Fatal(err)
	}
	w.pending(0, 0)
	if s.balance(s.shirt, 12) != 6 || s.balance(s.mug, 12) != 0 || len(s.order(w.id).Shipments) != 3 {
		t.Fatal("wrong stock or shipment count after version refresh")
	}
}

func TestConfirmedRefundAmountOnlyAllowsShipment(t *testing.T) {
	s := newShop(t)
	w := capturedOrder(t, s, ManualLine{ProductID: s.shirt, Quantity: 1})
	line := s.order(w.id).LineItems[0].ID
	w.confirm(RefundInput{Amount: "23.80", RefundPayment: true})
	w.pending(1)
	if _, err := s.svc.CreateShipment(t.Context(), s.actor, w.id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}}); err != nil {
		t.Fatal(err)
	}
	w.project(true, func() { w.pending(0) })
	if s.balance(s.shirt, 12) != 7 || s.order(w.id).TotalRefunded != "23.80" || s.count("SELECT count(*) FROM commerce.order_line_fulfillment WHERE line_id=$1 AND cancelled_qty=0 AND shipped_qty=1", line) != 1 {
		t.Fatal("amount-only refund changed physical units")
	}
}
