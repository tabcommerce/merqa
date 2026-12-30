package paymentoutbox

import (
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func (f fixture) paymentDeadline(t *testing.T, want bool) {
	t.Helper()
	rows, err := sqlc.New(f.db).RuntimeDeadlines(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Name == "payment_outbox" {
			if !want {
				t.Error("unnecessary payment sweep")
			}
			return
		}
	}
	if want {
		t.Fatal("repaired refund stock has no payment_outbox deadline")
	}
}

func TestReconcileRestockWithoutRefundReplay(t *testing.T) {
	db := pgtest.PristinePool(t)
	pgtest.Store(t, db)
	f := fixture{db}
	f.exec(t, `INSERT INTO commerce.orders(id,version,refunded_total) VALUES(1,8,7);
 INSERT INTO commerce.order_lines(order_id,id,owner_id,quantity,deducted_qty) VALUES(1,1,8,2,2),(1,2,8,2,2);
 INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,amount,restocked) VALUES(1,gen_random_uuid(),7,false);
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 SELECT order_id,gen_random_uuid(),'order.refund.request','prepared',jsonb_build_object('Command',ledger_refund_id,'Restock',true)
 FROM commerce.order_refunds;
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
 SELECT order_id,id,x.line,2,x.net,0 FROM commerce.order_refunds CROSS JOIN (VALUES(1,3),(2,4)) x(line,net);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder,refund_unshipped)
 VALUES(1,1,1,8,1,1,false,1),(1,2,1,8,2,1,false,1),(1,3,2,8,2,2,false,2);
 INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1),(2,2);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(8);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(8,1,0);
 INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
 SELECT 1,ledger_refund_id,x.line,8,x.loc,x.qty FROM commerce.order_refunds CROSS JOIN (VALUES(1,1,1),(1,2,1),(2,2,2)) x(line,loc,qty)`)
	s := Service{DB: db}
	if err := s.reconcileRestock(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.count(t, 3, "SELECT count(*) FROM commerce.stock_restock_pending")
	f.count(t, 0, "SELECT count(*) FROM commerce.stock_movements")
	f.paymentDeadline(t, false)
	f.exec(t, "INSERT INTO commerce.stock_balances VALUES(8,2,4)")
	f.paymentDeadline(t, true)
	for range 2 {
		if err := s.reconcileRestock(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	f.paymentDeadline(t, false)
	f.count(t, 0, "SELECT count(*) FROM commerce.stock_restock_pending")
	f.count(t, 2, "SELECT count(*) FROM commerce.stock_movements WHERE delta IN (1,3)")
	f.count(t, 2, "SELECT count(*) FROM commerce.order_lines WHERE deducted_qty=0")
	f.count(t, 1, "SELECT count(*) FROM commerce.orders WHERE version=8 AND refunded_total=7")
	f.count(t, 1, "SELECT count(*) FROM commerce.order_refunds WHERE amount=7 AND restocked")
}

func TestPaidCheckoutDeductsOnlyPhysicalPlanUnits(t *testing.T) {
	n := newNativeCheckout(t, 5)
	checkout, order := n.order(3)
	// Three lines share an owner. The first has one ready and two backordered
	// units, the second is entirely backordered, and the third is ready.
	n.exec("UPDATE commerce.order_fulfillment_plans SET quantity=1 WHERE order_id=$1", order)
	n.exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
 SELECT order_id,2,id,7,1,2,true FROM commerce.order_lines WHERE order_id=$1`, order)
	n.exec(`WITH added AS (
 INSERT INTO commerce.order_lines(order_id,owner_id,quantity,deducted_qty) VALUES($1,7,2,0),($1,7,1,0) RETURNING id,order_id,quantity)
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
 SELECT order_id,quantity+2,id,7,1,quantity,quantity=2 FROM added`, order)
	n.send(n.projection(checkout, uuid.New(), "prepare"), 200)
	settle := n.projection(checkout, uuid.New(), "settle_paid")
	for range 2 {
		if w := n.send(settle, 200); w.Stock != "deducted" {
			t.Fatalf("settlement: %+v", w)
		}
	}
	if balance, held, moves, _, _, _ := n.stock(order); balance != 3 || held != 0 || moves != 1 {
		t.Fatalf("balance=%d held=%d moves=%d", balance, held, moves)
	}
	var ok bool
	n.scan(`SELECT count(*)=3 AND bool_and(deducted_qty IS NOT DISTINCT FROM CASE quantity WHEN 2 THEN 0 ELSE 1 END)
 AND sum(deducted_qty)=2 FROM commerce.order_lines WHERE order_id=$1`, []any{order}, &ok)
	if !ok {
		t.Fatal("credited backordered units or lost line attribution")
	}
}

func TestLockedInventoryDefersConfirmedRefundUntilUnlock(t *testing.T) {
	t.Run("before shipment", func(t *testing.T) { deferredRefund(t, false, false) })
	t.Run("after first shipment", func(t *testing.T) { deferredRefund(t, true, false) })
	t.Run("cancel backorder after shipment", func(t *testing.T) { deferredRefund(t, true, true) })
}

func deferredRefund(t *testing.T, firstShipped, backorder bool) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	pgtest.Store(t, db)
	f := fixture{db}
	cmd, receipt, checkout := uuid.New(), uuid.New(), uuid.New()
	f.exec(t, `INSERT INTO commerce.store_settings(inventory_locked) VALUES(true);
 INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1),(2,2);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(7);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(7,1,2),(7,2,2)`)
	f.exec(t, `INSERT INTO commerce.orders(id,checkout_id,provider_reference,version,currency,price_decimals,total_amount,tax_total,refunded_total)
 VALUES(51,$1,'payment',7,'USD',2,31,1,0)`, checkout)
	f.exec(t, `INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,deducted_qty,total_net,total_tax) VALUES(83,51,7,2,2,20,2);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder) VALUES(51,1,83,7,1,1,false),(51,2,83,7,2,1,false)`)
	credit := 1
	if firstShipped {
		credit = 2
		f.exec(t, `WITH h AS (INSERT INTO commerce.order_fulfillments(order_id,location_id) VALUES (51,1) RETURNING id)
      INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
      SELECT 51,h.id,83,1,1 FROM h`)
	}
	if backorder {
		f.exec(t, "UPDATE commerce.order_fulfillment_plans SET backorder=true WHERE position=2; UPDATE commerce.order_lines SET deducted_qty=1 WHERE id=83")
	}
	f.exec(t, `INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 VALUES(51,gen_random_uuid(),'order.refund.request','completed',jsonb_build_object('Command',$1::uuid,'Restock',true))`, cmd)
	f.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale)
 VALUES($1,'native',$2,2,1,'test','test','account',1,'payment','USD',3100,51,7,2)`, receipt, checkout.String())
	f.exec(t, `INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version)
 VALUES($1,$2,gen_random_uuid(),sha256('intent'),1100,0,'{"83":{"quantity":1,"net":1000,"taxes":{"9":100}}}','online','confirmed','refund',7)`, receipt, cmd)
	arg := sqlc.ApplyNativeRefundParams{EventID: uuid.New()}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.payment_outbox(event_id,business_key,topic,body,state,due_at,job_id,wake_hash)
 VALUES($1,$2,'payment.recheck','fact','working',now()+interval '60 seconds',4,sha256('wake')) RETURNING digest,wake_hash`, arg.EventID, "refund:"+cmd.String()).Scan(&arg.Digest, &arg.WakeHash); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(db)
	svc := Service{DB: db}
	for range 2 {
		row, err := q.ApplyNativeRefund(ctx, arg)
		if err != nil || len(row.Owners) != 0 {
			t.Fatalf("locked refund: %v %+v", err, row.Owners)
		}
		if err := svc.reconcileRestock(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if backorder {
		f.count(t, 1, "SELECT count(*) FROM commerce.order_line_fulfillment WHERE line_id=83 AND pending_qty=0 AND cancelled_qty=1 AND shipped_refund_qty=0")
		f.count(t, 1, "SELECT count(*) FROM commerce.order_lines WHERE id=83 AND deducted_qty=1")
		f.count(t, 0, "SELECT count(*) FROM commerce.order_fulfillment_plans WHERE refund_shipped+refund_unshipped<>0")
		f.count(t, 0, "SELECT count(*) FROM commerce.stock_restock_pending")
		f.count(t, 0, "SELECT count(*) FROM commerce.stock_movements")
		f.count(t, 2, "SELECT count(*) FROM commerce.stock_balances WHERE quantity=2")
		return
	}
	// A worker that selected its candidate before the lock also has to stop.
	if owners, err := q.ReconcileRefundStock(ctx, sqlc.ReconcileRefundStockParams{OrderID: 51, CommandID: cmd}); err != nil || len(owners) != 0 {
		t.Fatalf("bypassed stock lock: %v %+v", err, owners)
	}
	f.count(t, 1, "SELECT count(*) FROM commerce.order_refunds WHERE ledger_refund_id=$1 AND amount=11 AND NOT restocked", cmd)
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_restock_pending WHERE command_id=$1 AND line_id=83 AND owner_id=7 AND location_id=$2 AND quantity=1", cmd, credit)
	f.count(t, 1, "SELECT count(*) FROM commerce.order_lines WHERE id=83 AND deducted_qty=2")
	f.count(t, 2, "SELECT count(*) FROM commerce.stock_balances WHERE quantity=2")
	f.count(t, 1, "SELECT count(*) FROM commerce.order_fulfillment_plans WHERE location_id=$1 AND refund_unshipped=1 AND refund_shipped=0", credit)
	f.count(t, 0, "SELECT count(*) FROM commerce.stock_movements")
	f.exec(t, "DELETE FROM commerce.payment_outbox")
	f.paymentDeadline(t, false)
	f.exec(t, "UPDATE commerce.store_settings SET inventory_locked=false")
	f.paymentDeadline(t, true)
	for range 2 {
		if err := svc.reconcileRestock(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.count(t, 1, "SELECT count(*) FROM commerce.order_refunds WHERE ledger_refund_id=$1 AND amount=11 AND restocked", cmd)
	f.count(t, 1, "SELECT count(*) FROM commerce.orders WHERE id=51 AND refunded_total=11 AND version=8")
	f.count(t, 1, "SELECT count(*) FROM commerce.order_lines WHERE id=83 AND deducted_qty=1")
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_balances WHERE quantity=3 AND location_id=$1", credit)
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_movements WHERE delta=1 AND reason='order_refunded' AND location_id=$1", credit)
	f.count(t, 0, "SELECT count(*) FROM commerce.stock_restock_pending")
}

func TestPermanentHoldBlocksReservationAndLateSettlement(t *testing.T) {
	n := newNativeCheckout(t, 3)
	late, order := n.order(2)
	n.send(n.projection(late, uuid.New(), "prepare"), 200)
	n.exec("UPDATE commerce.stock_holds SET expires_at=now()-interval '1 second' WHERE order_id=$1", order)
	n.exec("INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at) VALUES(7,1,2,NULL)")
	other, competing := n.order(2)
	if w := n.send(n.projection(other, uuid.New(), "prepare"), 200); w.Stock != "stock_shortfall" {
		t.Fatalf("competing checkout reserved held units: %+v", w)
	}
	if _, held, _, _, _, _ := n.stock(competing); held != 0 {
		t.Fatalf("competing hold: %d", held)
	}
	if w := n.send(n.projection(late, uuid.New(), "settle_paid"), 200); w.Stock != "stock_shortfall" {
		t.Fatalf("late settlement took held units: %+v", w)
	}
	if b, _, moves, _, _, _ := n.stock(order); b != 3 || moves != 0 {
		t.Fatalf("balance=%d moves=%d", b, moves)
	}
	var held int64
	n.scan("SELECT sum(quantity) FROM commerce.stock_holds WHERE owner_id=7 AND expires_at IS NULL", nil, &held)
	if held != 2 {
		t.Fatalf("permanent hold: %d", held)
	}
}

func TestCheckoutRechecksSharedOnlineCapacity(t *testing.T) {
	for name, change := range map[string]string{
		"unassigned hold":  "INSERT INTO commerce.stock_holds(owner_id,quantity) VALUES(7,2)",
		"debt":             "INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(0,0,false) ON CONFLICT DO NOTHING; INSERT INTO commerce.stock_balances VALUES(7,0,-2)",
		"offline location": "UPDATE commerce.stock_locations SET fulfills_online=false WHERE location_id=1",
	} {
		t.Run(name, func(t *testing.T) {
			n := newNativeCheckout(t, 3)
			checkout, order := n.order(2)
			n.send(n.projection(checkout, uuid.New(), "prepare"), 200)
			n.exec("UPDATE commerce.stock_holds SET expires_at=now()-interval '1 minute' WHERE order_id=$1", order)
			n.exec(change)
			competing, _ := n.order(2)
			for _, p := range []struct {
				checkout  uuid.UUID
				operation string
			}{{competing, "prepare"}, {checkout, "settle_paid"}} {
				if w := n.send(n.projection(p.checkout, uuid.New(), p.operation), 200); w.Stock != "stock_shortfall" {
					t.Errorf("%s ignored shared online capacity: %s", p.operation, w.Stock)
				}
			}
			var ok bool
			n.scan(`SELECT quantity=3 AND NOT EXISTS(SELECT FROM commerce.stock_movements) FROM commerce.stock_balances WHERE owner_id=7 AND location_id=1`, nil, &ok)
			if !ok {
				t.Fatal("committed a shortfall")
			}
		})
	}
}
