package paymentoutbox

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// Both refunds requested stock. The first command already consumed the
// unshipped unit at 13. Only the shipped unit at 12 can still be posted.
func TestRestockRequiresExclusiveWarehouseCredit(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	f := fixture{db}
	f.exec(t, `INSERT INTO commerce.stock_locations(location_id,rank) VALUES(12,1),(13,2);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(7);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(7,12,0),(7,13,1);
 INSERT INTO commerce.orders(id,version,refunded_total,total_amount) VALUES(1,8,40,40);
 INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,deducted_qty,total_net) VALUES(8,1,7,2,1,40);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder,refund_unshipped,refund_shipped)
 VALUES(1,1,8,7,12,1,false,0,1),(1,2,8,7,13,1,false,1,0);
 WITH h AS (INSERT INTO commerce.order_fulfillments(order_id,location_id) VALUES(1,12) RETURNING id)
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
 SELECT 1,id,8,1,1 FROM h;
 INSERT INTO commerce.order_refunds(id,order_id,kind,amount,ledger_refund_id,restocked)
 VALUES(1,1,'online',20,gen_random_uuid(),true),(2,1,'online',20,gen_random_uuid(),false);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,matched_return_qty,cancelled_qty)
 VALUES(1,1,8,1,20,0,0,1),(1,2,8,1,20,0,0,0);
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 SELECT order_id,gen_random_uuid(),'order.refund.request','prepared',
 jsonb_build_object('Command',ledger_refund_id,'Restock',true,'Lines','[{"LineID":8,"Quantity":1}]'::jsonb)
 FROM commerce.order_refunds;
 INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id)
 VALUES(7,13,0,1,1,1,'order_refunded','order','1');
 INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
 SELECT order_id,ledger_refund_id,8,7,13,1 FROM commerce.order_refunds WHERE id=2`)
	var cmd uuid.UUID
	if err := db.QueryRow(ctx, "SELECT command_id FROM commerce.stock_restock_pending").Scan(&cmd); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(db)
	if _, err := q.LockRecoverableRestock(ctx, sqlc.LockRecoverableRestockParams{Skipped: []uuid.UUID{}}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("selected a spent warehouse credit: %v", err)
	}
	// Even an already-selected command must recheck the evidence at write time.
	owners, err := q.ReconcileRefundStock(ctx, sqlc.ReconcileRefundStockParams{OrderID: 1, CommandID: cmd})
	if err != nil || len(owners) != 0 {
		t.Errorf("changed stock using another refund's warehouse: %v %v", owners, err)
	}
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_restock_pending WHERE command_id=$1 AND location_id=13", cmd)
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_movements")
	f.count(t, 1, "SELECT count(*) FROM commerce.order_lines WHERE id=8 AND deducted_qty=1")
	// Do not let the first invalid order starve later recoverable orders.
	f.exec(t, `INSERT INTO commerce.stock_owners(owner_id) VALUES(9);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(9,12,0);
 INSERT INTO commerce.orders(id,version,refunded_total,total_amount) VALUES(2,2,10,10);
 INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,deducted_qty,total_net) VALUES(9,2,9,1,1,10);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,refund_unshipped)
 VALUES(2,1,9,9,12,1,1);
 INSERT INTO commerce.order_refunds(id,order_id,kind,amount,ledger_refund_id,restocked)
 VALUES(3,2,'online',10,gen_random_uuid(),false);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
 VALUES(2,3,9,1,10,0);
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 SELECT order_id,gen_random_uuid(),'order.refund.request','prepared',jsonb_build_object('Command',ledger_refund_id,'Restock',true)
 FROM commerce.order_refunds WHERE id=3;
 INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
 SELECT order_id,ledger_refund_id,9,9,12,1 FROM commerce.order_refunds WHERE id=3`)
	svc := Service{DB: db}
	if err := svc.reconcileRestock(ctx); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=1 AND location_id=13")
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_balances WHERE owner_id=9 AND quantity=1")
	f.exec(t, "UPDATE commerce.stock_restock_pending SET location_id=12 WHERE order_id=1")
	for range 2 {
		if err := svc.reconcileRestock(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.count(t, 0, "SELECT count(*) FROM commerce.stock_restock_pending")
	f.count(t, 2, "SELECT count(*) FROM commerce.stock_balances WHERE owner_id=7 AND quantity=1")
	f.count(t, 2, "SELECT count(*) FROM commerce.stock_movements WHERE owner_id=7 AND delta=1")
	f.count(t, 1, "SELECT count(*) FROM commerce.order_lines WHERE id=8 AND deducted_qty=0")
	f.count(t, 2, "SELECT count(*) FROM commerce.order_refunds WHERE order_id=1 AND restocked")
}
