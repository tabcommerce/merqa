package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestRefundPreservesReturnAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		receiveFirst             int
		close                    string
		amountOnly               bool
		wantMatched, wantShipped int
	}{
		{name: "receive after refused refund", wantMatched: 1},
		{name: "receive before refund", receiveFirst: 2, wantMatched: 1},
		{name: "partial receipt", receiveFirst: 1, wantMatched: 1},
		{name: "cancel releases authorization", close: "cancelled", wantShipped: 1},
		{name: "close waives remainder", receiveFirst: 1, close: "closed", wantMatched: 1, wantShipped: 1},
		{name: "amount only", amountOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			ctx := t.Context()
			id, line := s.shippedOrder()
			s.paid(id)
			if _, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 2}}}); err != nil {
				t.Fatal(err)
			}
			var rid string
			run := func(action string, n int) {
				t.Helper()
				in := OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size"}
				yes := true
				if action == "return-close" {
					in.State = tc.close
				} else {
					in.Lines = []OperationLine{{ID: line, Quantity: n, Restock: &yes}}
				}
				out, err := s.svc.Operate(ctx, s.actor, id, action, rid, in)
				if err != nil || out.Status != "saved" || out.ReturnID == "" {
					t.Fatal(action, out, err)
				}
				rid = out.ReturnID
			}
			refund := func(n int, restock bool) error {
				in := RefundInput{IdempotencyKey: uuid.NewString(), Amount: "10.00", Restock: restock}
				if n > 0 {
					in.Items = []RefundLine{{ID: line, Quantity: n}}
				}
				_, err := s.svc.Refund(ctx, s.actor, id, in)
				return err
			}
			run("return-authorize", 2)
			if tc.receiveFirst > 0 {
				run("return-receive", tc.receiveFirst)
			}
			if tc.close != "" {
				run("return-close", 0)
			}
			if tc.close == "" && tc.receiveFirst < 2 && !tc.amountOnly {
				refused(t, refund(tc.receiveFirst+1, false), 409, "return_unavailable")
				if tc.receiveFirst == 0 {
					refused(t, refund(1, true), 409, "return_unavailable")
				}
				if s.order(id).TotalRefunded != "0.00" {
					t.Fatal("rejected refund moved money")
				}
			}
			if tc.close == "" && tc.receiveFirst == 0 && !tc.amountOnly {
				run("return-receive", 2)
			}
			if err := refund(tc.wantMatched+tc.wantShipped, false); err != nil {
				t.Fatal(err)
			}
			if tc.close == "" && (tc.receiveFirst == 1 || tc.amountOnly) {
				if tc.receiveFirst == 1 {
					refused(t, refund(1, false), 409, "return_unavailable")
				}
				run("return-receive", 2-tc.receiveFirst)
			}
			received := 2
			if tc.close != "" {
				received = tc.receiveFirst
			}
			if s.count(`SELECT count(*) FROM commerce.order_line_fulfillment WHERE line_id=$1 AND received_qty=$2
			AND matched_return_qty=$3 AND shipped_refund_qty=$4 AND cancelled_qty=0`, line, received, tc.wantMatched, tc.wantShipped) != 1 ||
				s.balance(s.shirt, 12) != int64(6+received) {
				t.Fatal("refund and receipt consumed the same shipped units")
			}
		})
	}
}

func TestReturnOverlapDoesNotBlockUnrelatedShipment(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	s.exec("UPDATE commerce.stock_balances SET quantity=2 WHERE owner_id=$1", s.mug)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 2}, ManualLine{ProductID: s.mug, Quantity: 2})
	s.paid(id)
	lines := s.order(id).LineItems
	shirt, mug := lines[0].ID, lines[1].ID
	shipment := func(line int64, n int) ShipmentInput {
		return ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: n}}}
	}
	if _, err := s.svc.CreateShipment(ctx, s.actor, id, shipment(shirt, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.CreateShipment(ctx, s.actor, id, shipment(mug, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.Refund(ctx, s.actor, id, RefundInput{IdempotencyKey: uuid.NewString(), Amount: "23.80", Items: []RefundLine{{ID: shirt, Quantity: 1}}}); err != nil {
		t.Fatal(err)
	}
	// Recreate an already overbooked authorization from before the refund guard.
	rid := uuid.New()
	s.exec(`WITH r AS (INSERT INTO commerce.order_returns(id,order_id,status) VALUES($1,$2,'authorized') RETURNING id,order_id)
		INSERT INTO commerce.order_return_lines(order_id,return_id,fulfillment_id,line_id,authorized_qty)
		SELECT r.order_id,r.id,f.fulfillment_id,f.line_id,2 FROM r JOIN commerce.order_fulfillment_lines f ON f.order_id=r.order_id WHERE f.line_id=$3`, rid, id, shirt)
	yes := true
	_, err := s.svc.Operate(ctx, s.actor, id, "return-receive", rid.String(), OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Lines: []OperationLine{{ID: shirt, Quantity: 2, Restock: &yes}}})
	refused(t, err, 409, "return_unavailable")
	if s.balance(s.shirt, 12) != 6 {
		t.Fatal("credited overbooked receipt")
	}
	parcel := func(line int64) int64 {
		for _, p := range s.order(id).Shipments {
			if p.Items[0].LineItemID == line {
				return p.ID
			}
		}
		t.Fatal("missing parcel")
		return 0
	}
	_, err = s.svc.DeleteShipment(ctx, s.actor, id, parcel(shirt))
	refused(t, err, 409, "return_unavailable")
	if _, err = s.svc.UpdateShipment(ctx, s.actor, id, parcel(mug), shipment(mug, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.svc.DeleteShipment(ctx, s.actor, id, parcel(mug)); err != nil {
		t.Fatal(err)
	}
	if got := s.order(id).LineItems[1].PendingQuantity; got != 2 {
		t.Fatalf("pending mugs = %d", got)
	}
}

func TestReturnRespectsUnprojectedRefund(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.mug)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 3}, ManualLine{ProductID: s.mug, Quantity: 1})
	s.paid(id)
	lines := s.order(id).LineItems
	shirt, mug := lines[0].ID, lines[1].ID
	if _, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirt, Quantity: 2}, {LineItemID: mug, Quantity: 1}}}); err != nil {
		t.Fatal(err)
	}
	s.exec(`UPDATE commerce.orders SET payment_method='card',provider_reference='charge',checkout_id=gen_random_uuid() WHERE id=$1`, id)
	cmd := uuid.New()
	s.exec(`WITH c AS (
		INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,
			connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale)
		SELECT gen_random_uuid(),'native',checkout_id::text,1,1,'test','test','store',1,provider_reference,currency,8092,id,version,2
		FROM commerce.orders WHERE id=$1 RETURNING id)
		INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state)
		SELECT id,$2,gen_random_uuid(),sha256('intent'),4760,0,
			jsonb_build_object($3::bigint::text,jsonb_build_object('quantity',2,'net',4000,'taxes',jsonb_build_object('1',760))),
			'online','pending' FROM c`, id, cmd, shirt)
	// One of the two requested units can still cancel the unshipped shirt.
	check := func(want int) {
		t.Helper()
		ops, err := s.svc.Operations(ctx, s.actor.StoreID, id)
		if err != nil || ops.Lines[0].Returnable != want || ops.Lines[1].Returnable != 1 {
			t.Fatalf("returnable lines: %+v, want %d shirts and 1 mug: %v", ops.Lines, want, err)
		}
	}
	authorize := func(n int) error {
		_, err := s.svc.Operate(ctx, s.actor, id, "return-authorize", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: shirt, Quantity: n}}})
		return err
	}
	check(1)
	refused(t, authorize(2), 409, "return_unavailable")
	s.exec("UPDATE commerce.payment_refunds SET state='confirmed',refund_reference='ref' WHERE command_id=$1", cmd)
	check(1)
	refused(t, authorize(2), 409, "return_unavailable")
	// Jobs commits the order projection before the ledger acknowledges it.
	// The corresponding confirmed claim must no longer reserve these units.
	s.exec(`WITH r AS (
		INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,kind,provider_reference,amount,tax_amount)
		VALUES($1,$2,'online','ref',47.60,7.60) RETURNING id,order_id)
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,taxes_by_rate)
		SELECT order_id,id,$3,2,40,7.60,'{"1":7.60}' FROM r`, id, cmd, shirt)
	check(1)
	if err := authorize(1); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestAuthorizedReturnKeepsItsWarehouse(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.shirt)
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
	s.stock(s.shirt, 13, 1)
	id, line := s.shippedOrder()
	s.paid(id)
	var first int64
	for _, loc := range []int64{12, 13} {
		order, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
		if err != nil {
			t.Fatal(err)
		}
		if loc == 12 {
			first = order.Shipments[0].ID
		}
	}
	yes := true
	run := func(action, rid string) string {
		t.Helper()
		out, err := s.svc.Operate(ctx, s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, ShipmentID: first, Quantity: 1, Restock: &yes}}})
		if err != nil || out.Status != "saved" {
			t.Fatal(action, out, err)
		}
		return out.ReturnID
	}
	rid := run("return-authorize", "")
	if _, err := s.svc.Refund(ctx, s.actor, id, RefundInput{IdempotencyKey: uuid.NewString(), Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: true}); err != nil {
		t.Fatal(err)
	}
	if s.balance(s.shirt, 12) != 0 || s.balance(s.shirt, 13) != 1 {
		t.Fatal("refund credited the reserved shipment")
	}
	run("return-receive", rid)
	if s.balance(s.shirt, 12) != 1 || s.balance(s.shirt, 13) != 1 {
		t.Fatal("receipt lost its warehouse")
	}
}
