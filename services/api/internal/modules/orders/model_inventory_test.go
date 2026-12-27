package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestRestockReturnedRowsOnly(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	s.paid(id)
	ctx := t.Context()
	if _, e := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 2}}}); e != nil {
		t.Fatal(e)
	}
	run := func(action, rid string) (OperationOutcome, error) {
		yes := true
		return s.svc.Operate(ctx, s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Wrong size", Lines: []OperationLine{{ID: line, Quantity: 2, Restock: &yes}}})
	}
	auth, err := run("return-authorize", "")
	if err != nil {
		t.Fatal(err)
	}
	s.exec("DELETE FROM commerce.stock_balances WHERE owner_id=$1 AND location_id=12", s.shirt)
	if _, err = run("return-receive", auth.ReturnID); err == nil {
		t.Fatal("reported receipt with missing warehouse")
	}
	if s.count("SELECT count(*) FROM commerce.order_return_lines WHERE line_id=$1 AND received_qty=0 AND restocked_qty=0", line) != 1 ||
		s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=2", line) != 1 {
		t.Fatal("released deduction or counted receipt without a stock movement")
	}
	s.exec("INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES ($1,12,6)", s.shirt)
	if _, err = run("return-receive", auth.ReturnID); err != nil || s.balance(s.shirt, 12) != 8 {
		t.Fatalf("receipt after repair: %v", err)
	}
}

func TestSplitReturnRestoresOriginalShipment(t *testing.T) {
	s := newShop(t)
	s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.shirt)
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
	s.stock(s.shirt, 13, 1)
	id, line := s.shippedOrder()
	s.paid(id)
	ctx := t.Context()
	var selected int64
	for _, loc := range []int64{12, 13} {
		o, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, sh := range o.Shipments {
			if sh.LocationID != nil && *sh.LocationID == 13 {
				selected = sh.ID
			}
		}
	}
	authorize := func(shipment int64) (OperationOutcome, error) {
		return s.svc.Operate(ctx, s.actor, id, "return-authorize", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Wrong size", Lines: []OperationLine{{ID: line, Quantity: 1, ShipmentID: shipment}}})
	}
	_, err := authorize(0)
	refused(t, err, 409, "return_unavailable")
	auth, err := authorize(selected)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.svc.DeleteShipment(ctx, s.actor, id, selected)
	refused(t, err, 409, "return_unavailable")
	yes := true
	_, err = s.svc.Operate(ctx, s.actor, id, "return-receive", auth.ReturnID, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Lines: []OperationLine{{ID: line, Quantity: 1, Restock: &yes}}})
	if err != nil || s.balance(s.shirt, 12) != 0 || s.balance(s.shirt, 13) != 1 {
		t.Fatalf("wrong return location: %v", err)
	}
	ops, err := s.svc.Operations(ctx, s.actor.StoreID, id)
	if err != nil || len(ops.Returns) != 1 || len(ops.Returns[0].Receipts) != 1 || len(ops.Returns[0].Receipts[0].Dispositions) != 1 {
		t.Fatalf("missing receipt evidence: %+v %v", ops.Returns, err)
	}
	if d := ops.Returns[0].Receipts[0].Dispositions[0]; d != (ReturnDisposition{ID: line, ShipmentID: selected, LocationID: 13, Received: 1, Restocked: 1}) {
		t.Fatalf("receipt did not record source and disposition: %+v", d)
	}
}

func TestPendingRestockReservesOrderDeduction(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	s.paid(id)
	command := uuid.New()
	s.exec("INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity) VALUES($1,$2,$3,$4,12,1)", id, command, line, s.shirt)
	ops, err := s.svc.Operations(t.Context(), s.actor.StoreID, id)
	if err != nil || ops.PendingOperation == nil || ops.PendingOperation.Key != command.String() || ops.PendingOperation.Action != "refund.restock" {
		t.Fatalf("missing pending restock: %+v %v", ops.PendingOperation, err)
	}
	_, err = s.svc.Refund(t.Context(), s.actor, id, RefundInput{Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: true, IdempotencyKey: uuid.NewString()})
	refused(t, err, 409, "stock_unavailable")
	if s.balance(s.shirt, 12) != 6 || s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=2", line) != 1 {
		t.Fatal("refund stole a pending stock adjustment")
	}
}

func TestManualOrderRespectsSharedOnlinePool(t *testing.T) {
	s := newShop(t)
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(0,0,false) ON CONFLICT DO NOTHING")
	s.stock(s.shirt, 0, -2)
	s.exec("INSERT INTO commerce.stock_holds(owner_id,location_id,quantity) VALUES($1,12,2),($1,NULL,3)", s.shirt)
	out, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "pending", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 2}}}})
	if err != nil || out.Status != "failed" || s.balance(s.shirt, 12) != 8 {
		t.Fatalf("sold reserved units: %+v %v", out, err)
	}
	s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	if s.balance(s.shirt, 12) != 7 {
		t.Fatal("last available unit not deducted")
	}
}

func TestReceiptSeparatesDamageFromUntrackedUnits(t *testing.T) {
	s := newShop(t)
	untracked := s.product("Hat", "6.00", false, false)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1}, ManualLine{ProductID: untracked, Quantity: 1})
	s.paid(id)
	o := s.order(id)
	no := false
	var items []ShipmentItem
	var lines []OperationLine
	for _, l := range o.LineItems {
		items = append(items, ShipmentItem{LineItemID: l.ID, Quantity: 1})
		lines = append(lines, OperationLine{ID: l.ID, Quantity: 1, Restock: &no})
	}
	_, err := s.svc.CreateShipment(t.Context(), s.actor, id, ShipmentInput{Items: items})
	if err != nil {
		t.Fatal(err)
	}
	run := func(action, rid string) OperationOutcome {
		t.Helper()
		out, err := s.svc.Operate(t.Context(), s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Inspection", Lines: lines})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	auth := run("return-authorize", "")
	run("return-receive", auth.ReturnID)
	if got := s.count(`SELECT count(*) FROM commerce.order_return_lines r JOIN commerce.order_lines l ON l.id=r.line_id
        WHERE l.order_id=$1 AND coalesce(l.deducted_qty,0)=0 AND r.received_qty=1 AND r.restocked_qty=0
        AND ((l.product_id=$2 AND r.damaged_qty=1 AND r.other_qty=0) OR (l.product_id=$3 AND r.damaged_qty=0 AND r.other_qty=1))`, id, s.shirt, untracked); got != 2 || s.balance(s.shirt, 12) != 7 {
		t.Fatalf("wrong dispositions, %d matched", got)
	}
}

func TestRefundKeepsShipmentAndReturnAtRemainingWarehouse(t *testing.T) {
	for _, tc := range []struct {
		name           string
		first, shipped int64
	}{
		{"before shipment", 12, 0}, {"reverse warehouse priority", 13, 0},
		{"first warehouse already shipped", 12, 12}, {"second warehouse already shipped", 12, 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			ctx := t.Context()
			s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.shirt)
			if tc.first == 13 {
				s.exec("UPDATE commerce.stock_locations SET rank=3 WHERE location_id=12")
			}
			s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
			s.stock(s.shirt, 13, 1)
			id, line := s.shippedOrder()
			s.paid(id)
			ship := func(loc int64) error {
				_, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
				return err
			}
			credit := tc.first
			if tc.shipped != 0 {
				if err := ship(tc.shipped); err != nil {
					t.Fatal(err)
				}
				credit = 25 - tc.shipped
			}
			other := 25 - credit
			refund := RefundInput{IdempotencyKey: uuid.NewString(), Restock: true, Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}}
			for range 2 {
				order, err := s.svc.Refund(ctx, s.actor, id, refund)
				if err != nil {
					t.Fatal(err)
				}
				if s.balance(s.shirt, credit) != 1 || s.balance(s.shirt, other) != 0 {
					t.Fatalf("expected only warehouse %d to be credited", credit)
				}
				for _, location := range order.FulfillmentLocations {
					want := 0
					if tc.shipped == 0 && location.LocationID == other {
						want = 1
					}
					if location.Lines[0].Unfulfilled != want {
						t.Errorf("warehouse %d pending=%d, want %d", location.LocationID, location.Lines[0].Unfulfilled, want)
					}
				}
			}
			if tc.shipped == 0 {
				refused(t, ship(credit), 422, "location_mismatch")
				if err := ship(other); err != nil {
					t.Fatal(err)
				}
			}
			ops, err := s.svc.Operations(ctx, s.actor.StoreID, id)
			if err != nil || ops.Lines[0].Returnable != 1 {
				t.Fatalf("remaining shipped unit not returnable: %+v %v", ops.Lines, err)
			}
			yes := true
			act := func(action, rid string) OperationOutcome {
				t.Helper()
				out, err := s.svc.Operate(ctx, s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, Quantity: 1, Restock: &yes}}})
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			act("return-receive", act("return-authorize", "").ReturnID)
			if s.balance(s.shirt, other) != 1 || s.balance(s.shirt, credit) != 1 || s.count("SELECT count(*) FROM commerce.stock_movements WHERE reference_id=$1 AND delta=1 AND ((reason='order_refunded' AND location_id=$2) OR (reason='return' AND location_id=$3))", ref(id), credit, other) != 2 {
				t.Fatal("incorrect stock movement attribution")
			}
			if got := s.order(id).LineItems[0].PendingQuantity; got != 0 {
				t.Errorf("received unit reopened %d shipments", got)
			}
			refused(t, ship(credit), 422, "quantity_unavailable")
		})
	}
}

func TestRefundAfterSplitShipmentReservesOnlyCreditedSource(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.shirt)
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
	s.stock(s.shirt, 13, 1)
	id, line := s.shippedOrder()
	s.paid(id)
	sources := map[int64]int64{}
	for _, loc := range []int64{13, 12} {
		order, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range order.Shipments {
			sources[*f.LocationID] = f.ID
		}
	}
	if _, err := s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: true, IdempotencyKey: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	auth := func(loc int64) error {
		_, err := s.svc.Operate(ctx, s.actor, id, "return-authorize", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, Quantity: 1, ShipmentID: sources[loc]}}})
		return err
	}
	refused(t, auth(12), 409, "return_unavailable")
	if err := auth(13); err != nil {
		t.Fatal(err)
	}
	_, err := s.svc.DeleteShipment(ctx, s.actor, id, sources[12])
	refused(t, err, 409, "shipment_linked")
	if s.balance(s.shirt, 12) != 1 || s.balance(s.shirt, 13) != 0 {
		t.Fatal("wrong source credited")
	}
}
