package orders

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func TestInventoryLockRejectsRefundRestockButAllowsMoneyOnly(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id, line := s.shippedOrder()
	s.paid(id)
	in := RefundInput{IdempotencyKey: uuid.NewString(), Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: true}
	s.exec("UPDATE commerce.store_settings SET inventory_locked=true")
	before := s.version(id)
	_, err := s.svc.Refund(ctx, s.actor, id, in)
	refused(t, err, 409, "merqa_inventory_locked")
	if s.version(id) != before || s.count("SELECT count(*) FROM commerce.order_refunds WHERE order_id=$1", id) != 0 ||
		s.count("SELECT count(*) FROM commerce.order_operation_receipts WHERE order_id=$1 AND action='order.refund'", id) != 0 ||
		s.count("SELECT count(*) FROM commerce.order_notes WHERE order_id=$1 AND kind='refund_recorded'", id) != 0 {
		t.Fatal("locked refund changed the order or left a receipt")
	}
	// The refused key was never consumed and can record a money-only refund.
	in.Restock = false
	o, err := s.svc.Refund(ctx, s.actor, id, in)
	if err != nil || o.TotalRefunded != "23.80" || len(o.Refunds) != 1 {
		t.Fatalf("money-only refund: %+v %v", o, err)
	}
	if s.balance(s.shirt, 12) != 6 || s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=2", line) != 1 ||
		s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded'") != 0 {
		t.Fatal("locked refund adjusted stock")
	}
	s.exec("UPDATE commerce.store_settings SET inventory_locked=false")
	in.Restock, in.IdempotencyKey = true, uuid.NewString()
	if _, err = s.svc.Refund(ctx, s.actor, id, in); err != nil {
		t.Fatal(err)
	}
	s.exec("UPDATE commerce.store_settings SET inventory_locked=true")
	if _, err = s.svc.Refund(ctx, s.actor, id, in); err != nil || s.balance(s.shirt, 12) != 7 || s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded'") != 1 {
		t.Fatalf("committed refund replay under lock: %v", err)
	}
}

func TestInventoryLockRejectsCancellationWithoutPartialRefund(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id, line := s.shippedOrder()
	s.exec("UPDATE commerce.store_settings SET inventory_locked=true")
	_, err := s.svc.SetStatus(ctx, s.actor, id, "cancelled")
	refused(t, err, 409, "merqa_inventory_locked")
	s.paid(id)
	in := OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Cancel: &CancelOptions{Restock: true, RefundAmount: "53.54"}}
	_, err = s.svc.Operate(ctx, s.actor, id, "cancel", "", in)
	refused(t, err, 409, "merqa_inventory_locked")
	if s.version(id) != in.ExpectedVersion || s.balance(s.shirt, 12) != 6 ||
		s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=2", line) != 1 ||
		s.count("SELECT count(*) FROM commerce.order_refunds WHERE order_id=$1", id) != 0 ||
		s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_cancelled'") != 0 {
		t.Fatal("cancellation retained a refund or inventory write")
	}
	s.exec("UPDATE commerce.store_settings SET inventory_locked=false")
	if _, err = s.svc.Operate(ctx, s.actor, id, "cancel", "", in); err != nil || s.balance(s.shirt, 12) != 8 {
		t.Fatalf("cancel after unlock: %v", err)
	}
}

func TestInventoryLockRejectsReturnReceiptAndWriteOff(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	s.paid(id)
	ctx := t.Context()
	if _, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 2}}}); err != nil {
		t.Fatal(err)
	}
	auth, err := s.svc.Operate(ctx, s.actor, id, "return-authorize", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Wrong size", Lines: []OperationLine{{ID: line, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	s.exec("UPDATE commerce.store_settings SET inventory_locked=true")
	before := s.version(id)
	for _, post := range []bool{true, false} {
		in := OperationInput{Key: uuid.NewString(), ExpectedVersion: before, Lines: []OperationLine{{ID: line, Quantity: 2, Restock: &post}}}
		_, err = s.svc.Operate(ctx, s.actor, id, "return-receive", auth.ReturnID, in)
		refused(t, err, 409, "merqa_inventory_locked")
	}
	if s.version(id) != before || s.balance(s.shirt, 12) != 6 ||
		s.count("SELECT count(*) FROM commerce.order_return_lines WHERE line_id=$1 AND received_qty=0 AND restocked_qty=0", line) != 1 ||
		s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=2", line) != 1 ||
		s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='return'") != 0 {
		t.Fatal("return changed stock or consumed a deduction while locked")
	}
}

func TestInventoryLockRejectsManualStockDeductionOnly(t *testing.T) {
	s := newShop(t)
	s.exec("UPDATE commerce.store_settings SET inventory_locked=true")
	in := ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "pending", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}}
	_, err := s.svc.SaveManual(t.Context(), s.actor, in)
	refused(t, err, 409, "merqa_inventory_locked")
	if s.balance(s.shirt, 12) != 8 || s.count("SELECT count(*) FROM commerce.orders") != 0 || s.count("SELECT count(*) FROM commerce.stock_movements") != 0 {
		t.Fatal("manual order deducted locked stock")
	}
	s.place(ManualLine{ProductID: s.ebook, Quantity: 1})
}

func TestOrderInventoryPolicyLocksUntilCommit(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err = lockInventoryForWrite(ctx, sqlc.New(tx)); err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec(ctx, "SELECT inventory_locked FROM commerce.store_settings FOR UPDATE NOWAIT")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("inventory lock could change during adjustment: %v", err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	s.exec("UPDATE commerce.store_settings SET inventory_locked=true")
}
