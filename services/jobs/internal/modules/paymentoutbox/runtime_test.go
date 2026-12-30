package paymentoutbox

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

// Start with no other outbox work. The startup scan is the only way to
// discover these commands. All refunds have the same timestamp, so the
// second batch must survive an unchanged deadline and a contended order.
func TestRuntimeRestockAfterLostHint(t *testing.T) {
	f, svc := pendingBatch(t)
	f.paymentDeadline(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	held, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(t.Context())
	if _, err = held.Exec(ctx, "SELECT id FROM commerce.orders WHERE id=1 FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	db := svc.DB.(*pgxpool.Pool)
	s := schedule.New(db, svc.Logger)
	turns := make(chan struct{}, 4)
	jobs := []schedule.Job{{Name: "payment_outbox", Every: 250 * time.Millisecond, Timeout: 10 * time.Second, Run: func(c context.Context) {
		svc.Sweep(c)
		select {
		case turns <- struct{}{}:
		case <-c.Done():
		}
	}}}
	queue, err := s.RuntimeClient(jobs, nil)
	if err != nil {
		t.Fatal(err)
	}
	timer := wake.New(0)
	if err = s.RegisterRuntime(timer, jobs, queue); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = timer.Run(ctx) }()
	defer func() { cancel(); <-done; _ = queue.Stop(t.Context()) }()
	await := func() {
		t.Helper()
		select {
		case <-turns:
		case <-ctx.Done():
			t.Fatal("runtime failed to dispatch pending stock")
		}
	}
	await()
	f.count(t, 1, "SELECT count(*) FROM commerce.stock_restock_pending WHERE order_id=1")
	if err = held.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		var left int
		if err = f.db.QueryRow(ctx, "SELECT count(*) FROM commerce.stock_restock_pending").Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left == 0 {
			break
		}
		await()
	}
	f.paymentDeadline(t, false)
	f.count(t, 18, "SELECT quantity FROM commerce.stock_balances WHERE owner_id=8")
	f.count(t, 18, "SELECT count(DISTINCT reference_id) FROM commerce.stock_movements WHERE delta=1")
	f.count(t, 18, "SELECT count(*) FROM commerce.order_refunds WHERE restocked")
	f.count(t, 18, "SELECT count(*) FROM watermill_platform_events WHERE payload->>'type'='inventory.changed'")
	f.count(t, 0, "SELECT count(*) FROM commerce.payment_outbox")
}

func (f *fixture) subscribe(t *testing.T) {
	f.exec(t, `WITH actor AS (INSERT INTO users(email,name,password_hash) VALUES('events@example.test','test','fixture') RETURNING id)
 INSERT INTO application_installations(id,creator_id,name,topics,desired_state,revision,created_at,updated_at,config)
 SELECT gen_random_uuid(),id,'fixture','{order.cancelled,inventory.changed}','active',1,now(),now(),'fixture' FROM actor`)
}

func pendingBatch(t *testing.T) (*fixture, *Service) {
	t.Helper()
	f, svc := setup(t)
	pgtest.Store(t, f.db)
	f.subscribe(t)
	f.exec(t, `INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(8);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(8,1,0);
 INSERT INTO commerce.orders(id,version,refunded_total) SELECT i,8,7 FROM generate_series(1,18) i;
 INSERT INTO commerce.order_lines(order_id,id,owner_id,quantity,deducted_qty) SELECT id,id,8,1,1 FROM commerce.orders;
 INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,amount,restocked) SELECT id,lpad(id::text,32,'0')::uuid,7,false FROM commerce.orders;
 INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
 SELECT order_id,gen_random_uuid(),'order.refund.request','prepared',jsonb_build_object('Command',ledger_refund_id,'Restock',true)
 FROM commerce.order_refunds;
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
 SELECT order_id,id,order_id,1,7,0 FROM commerce.order_refunds;
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder,refund_unshipped)
 SELECT id,1,id,8,1,1,false,1 FROM commerce.orders;
 INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
 SELECT order_id,ledger_refund_id,order_id,8,1,1 FROM commerce.order_refunds`)
	return f, svc
}

// A run has time for fewer than 17 lock timeouts. The next run has to
// resume past those commands for another owner to make progress.
func TestRestockPastContendedBalances(t *testing.T) {
	f, svc := pendingBatch(t)
	f.exec(t, `INSERT INTO commerce.stock_owners(owner_id) VALUES(9);
	INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(9,1,0);
	UPDATE commerce.order_lines SET owner_id=9 WHERE order_id=18;
	UPDATE commerce.order_fulfillment_plans SET owner_id=9 WHERE order_id=18;
	UPDATE commerce.stock_restock_pending SET owner_id=9 WHERE order_id=18`)
	ctx := t.Context()
	held, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(ctx)
	if _, err = held.Exec(ctx, "SELECT owner_id FROM commerce.stock_balances WHERE owner_id=8 FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_ = svc.reconcileRestock(ctx)
		var available int
		if err = f.db.QueryRow(ctx, "SELECT quantity FROM commerce.stock_balances WHERE owner_id=9").Scan(&available); err != nil {
			t.Fatal(err)
		}
		if available == 1 {
			break
		}
	}
	f.count(t, 17, "SELECT count(*) FROM commerce.stock_restock_pending WHERE owner_id=8")
	f.count(t, 1, "SELECT quantity FROM commerce.stock_balances WHERE owner_id=9")
	if err = held.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = svc.reconcileRestock(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.count(t, 0, "SELECT count(*) FROM commerce.stock_restock_pending")
	f.count(t, 18, "SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded'")
}

func TestJobEventsRequireCurrentChange(t *testing.T) {
	f, svc := pendingBatch(t)
	ctx := t.Context()
	f.exec(t, "UPDATE commerce.orders SET source='storefront',order_state='cancelled' WHERE id=1")
	tx, err := svc.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	send := func() {
		t.Helper()
		if _, e := tx.Exec(ctx, `SELECT commerce.publish_job_changes('inventory.changed',ARRAY[8,9]::bigint[]),commerce.publish_job_changes('order.cancelled',ARRAY[1,2]::bigint[])`); e != nil {
			t.Fatal(e)
		}
	}
	send()
	var count int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM watermill_platform_events").Scan(&count); err != nil || count != 0 {
		t.Fatalf("published %d stale events: %v", count, err)
	}
	if _, err = tx.Exec(ctx, `UPDATE commerce.orders SET source='storefront',order_state='cancelled' WHERE id=2;
	UPDATE commerce.stock_balances SET quantity=quantity+1 WHERE owner_id=8`); err != nil {
		t.Fatal(err)
	}
	send()
	send()
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.count(t, 2, "SELECT count(*) FROM watermill_platform_events")
	f.count(t, 1, "SELECT count(*) FROM watermill_platform_events WHERE payload->>'type'='order.cancelled' AND payload#>>'{resource,id}'='2'")
	f.count(t, 1, "SELECT count(*) FROM watermill_platform_events WHERE payload->>'type'='inventory.changed' AND payload#>>'{resource,id}'='8'")
}
