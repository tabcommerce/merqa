package orders

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func (s *shop) pendingRefundRestock() (int64, int64, uuid.UUID) {
	s.t.Helper()
	id, line := s.shippedOrder()
	s.paid(id)
	cmd := uuid.New()
	s.exec("INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,amount,restocked) VALUES($1,$2,47.60,false)", id, cmd)
	s.exec(`INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 VALUES($1,gen_random_uuid(),'order.refund.request','prepared',jsonb_build_object('Command',$2::uuid,'Restock',true))`, id, cmd)
	s.exec(`INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
 SELECT order_id,id,$2,2,40,7.60 FROM commerce.order_refunds WHERE ledger_refund_id=$1`, cmd, line)
	s.exec("UPDATE commerce.order_fulfillment_plans SET quantity=1,refund_unshipped=1 WHERE order_id=$1", id)
	s.exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder,refund_unshipped)
 SELECT order_id,position+1,line_id,owner_id,13,1,false,1 FROM commerce.order_fulfillment_plans WHERE order_id=$1`, id)
	s.exec("INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity) VALUES($1,$2,$3,$4,12,1),($1,$2,$3,$4,13,1)", id, cmd, line, s.shirt)
	return id, line, cmd
}

func TestResolveRefundRestockAfterWarehouseRepair(t *testing.T) {
	s := newShop(t)
	id, line, cmd := s.pendingRefundRestock()
	ctx := t.Context()
	in := RestockResolution{Key: uuid.NewString(), ExpectedVersion: s.version(id), CommandID: cmd.String(), Decision: "post", Reason: "Checked both bins"}
	resolve := func(in RestockResolution) error {
		_, err := s.svc.ResolveRefundRestock(ctx, s.actor, id, in)
		return err
	}
	ops, err := s.svc.Operations(ctx, s.actor.StoreID, id)
	if err != nil || ops.PendingOperation == nil || len(ops.PendingOperation.Lines) != 2 || !ops.PendingOperation.Lines[0].BalanceExists || ops.PendingOperation.Lines[1].BalanceExists {
		t.Fatalf("missing pending detail: %+v %v", ops.PendingOperation, err)
	}
	invalid := in
	invalid.Reason = "   "
	if err := resolve(invalid); !errors.Is(err, ErrOperationInvalid) {
		t.Fatal("accepted empty reason", err)
	}
	invalid = in
	invalid.ExpectedVersion = versionToken(id, 0)
	refused(t, resolve(invalid), 409, "edit_conflict")
	invalid = in
	invalid.CommandID = uuid.NewString()
	refused(t, resolve(invalid), 409, "stock_unavailable")
	s.exec("UPDATE commerce.store_settings SET inventory_locked=true")
	refused(t, resolve(in), 409, "merqa_inventory_locked")
	s.exec("UPDATE commerce.store_settings SET inventory_locked=false")
	refused(t, resolve(in), 409, "stock_unavailable")
	if s.balance(s.shirt, 12) != 6 || s.count("SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=$1", id) != 2 {
		t.Fatal("partial warehouse adjustment")
	}
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank) VALUES(13,2)")
	s.stock(s.shirt, 13, 4)
	start := make(chan struct{})
	done := make(chan error, 2)
	for range 2 {
		go func() { <-start; done <- resolve(in) }()
	}
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	invalid = in
	invalid.Decision = "write_off"
	refused(t, resolve(invalid), 409, "idempotency_conflict")
	if s.balance(s.shirt, 12) != 7 || s.balance(s.shirt, 13) != 5 || s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded'") != 2 || s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=0", line) != 1 || s.count("SELECT count(*) FROM commerce.order_refunds WHERE ledger_refund_id=$1 AND amount=47.60 AND restocked", cmd) != 1 {
		t.Fatal("incorrect stock posting or payment mutation")
	}
	if s.count("SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=$1", id) != 0 || s.count("SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND NOT customer_visible AND body LIKE '%Checked both bins%'", id) != 1 {
		t.Fatal("resolution not consumed or audit duplicated")
	}
}

func TestWriteOffRefundRestockWithoutInventingStock(t *testing.T) {
	s := newShop(t)
	id, line, cmd := s.pendingRefundRestock()
	in := RestockResolution{Key: uuid.NewString(), ExpectedVersion: s.version(id), CommandID: cmd.String(), Decision: "write_off", Reason: "Carrier confirmed loss"}
	for range 2 {
		if _, err := s.svc.ResolveRefundRestock(t.Context(), s.actor, id, in); err != nil {
			t.Fatal(err)
		}
	}
	if s.balance(s.shirt, 12) != 6 || s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded'") != 0 || s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=0", line) != 1 || s.count("SELECT count(*) FROM commerce.order_refunds WHERE ledger_refund_id=$1 AND NOT restocked AND amount=47.60", cmd) != 1 {
		t.Fatal("write-off credited stock, changed money or retained deductions")
	}
	if s.count("SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=$1", id) != 0 || s.count(`SELECT count(*) FROM commerce.order_operation_receipts WHERE order_id=$1 AND response->>'actor_id'=$2 AND response->>'command_id'=$3 AND response->>'reason'='Carrier confirmed loss' AND response->>'decision'='write_off' AND jsonb_array_length(response->'lines')=2`, id, s.actor.UserID.String(), cmd.String()) != 1 {
		t.Fatal("lost write-off evidence")
	}
}

func TestResolveRefundRestockRollsBackWhenDeductionChanged(t *testing.T) {
	s := newShop(t)
	id, line, cmd := s.pendingRefundRestock()
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank) VALUES(13,2)")
	s.stock(s.shirt, 13, 4)
	s.exec("UPDATE commerce.order_lines SET deducted_qty=1 WHERE id=$1", line)
	in := RestockResolution{Key: uuid.NewString(), ExpectedVersion: s.version(id), CommandID: cmd.String(), Decision: "post", Reason: "Checked both bins"}
	_, err := s.svc.ResolveRefundRestock(t.Context(), s.actor, id, in)
	refused(t, err, 409, "stock_unavailable")
	if s.balance(s.shirt, 12) != 6 || s.balance(s.shirt, 13) != 4 ||
		s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded'") != 0 ||
		s.count("SELECT count(*) FROM commerce.order_refunds WHERE ledger_refund_id=$1 AND NOT restocked", cmd) != 1 ||
		s.count("SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=$1", id) != 2 ||
		s.version(id) != in.ExpectedVersion {
		t.Fatal("partial stock resolution survived a changed deduction")
	}
}

func TestCompetingRefundRestockDecisions(t *testing.T) {
	s := newShop(t)
	id, _, cmd := s.pendingRefundRestock()
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank) VALUES(13,2)")
	s.stock(s.shirt, 13, 4)
	ctx := t.Context()
	v := s.version(id)
	result := make(chan error, 2)
	start := make(chan struct{})
	for _, decision := range []string{"post", "write_off"} {
		go func() {
			<-start
			_, err := s.svc.ResolveRefundRestock(ctx, s.actor, id, RestockResolution{Key: uuid.NewString(), ExpectedVersion: v, CommandID: cmd.String(), Decision: decision, Reason: "Warehouse verification"})
			result <- err
		}()
	}
	close(start)
	wins := 0
	for range 2 {
		if err := <-result; err == nil {
			wins++
		} else {
			refused(t, err, 409, "edit_conflict")
		}
	}
	posted := s.count("SELECT count(*) FROM commerce.order_refunds WHERE ledger_refund_id=$1 AND restocked", cmd)
	if wins != 1 || s.count("SELECT count(*) FROM commerce.order_notes WHERE event_key=$1", "refund-restock:"+cmd.String()) != 1 ||
		s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded'") != 2*posted ||
		s.balance(s.shirt, 12) != 6+int64(posted) || s.balance(s.shirt, 13) != 4+int64(posted) {
		t.Fatalf("competing stock decisions, %d winners", wins)
	}
}

func TestResolveRestockRejectsUnreservedWarehouse(t *testing.T) {
	for _, decision := range []string{"post", "write_off"} {
		t.Run(decision, func(t *testing.T) {
			s := newShop(t)
			id, line, cmd := s.pendingRefundRestock()
			s.exec("INSERT INTO commerce.stock_locations(location_id,rank) VALUES(14,2)")
			s.stock(s.shirt, 14, 3)
			s.exec("UPDATE commerce.stock_restock_pending SET location_id=14 WHERE order_id=$1 AND location_id=13", id)
			in := RestockResolution{Key: uuid.NewString(), ExpectedVersion: s.version(id), CommandID: cmd.String(), Decision: decision, Reason: "Warehouse verification"}
			_, err := s.svc.ResolveRefundRestock(t.Context(), s.actor, id, in)
			refused(t, err, 409, "stock_unavailable")
			if s.balance(s.shirt, 14) != 3 || s.balance(s.shirt, 12) != 6 || s.count("SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=$1", id) != 2 || s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=2", line) != 1 || s.version(id) != in.ExpectedVersion {
				t.Fatal("an unproven resolution changed the order or stock")
			}
		})
	}
}
