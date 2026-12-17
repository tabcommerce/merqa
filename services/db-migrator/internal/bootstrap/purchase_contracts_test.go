package bootstrap

import (
	"context"
	"testing"
	"time"
)

func TestPurchaseContractMigrationRollback(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 41))
	up(t)
	holds(t, db, "controls disabled", `SELECT NOT(enrolling OR notices OR charging OR extensions OR quarantined) FROM commerce.purchase_settings`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "purchase data absent", `SELECT to_regclass('commerce.purchase_contracts') IS NULL AND to_regprocedure('commerce.reauthorize_purchase(uuid,bigint)') IS NULL`)
	up(t)
	run(t, db, `INSERT INTO commerce.purchase_plans(product_id,market_id,currency) VALUES (1,'home','USD');
 INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms)
 SELECT id,1,4,1000,'standard','terms' FROM commerce.purchase_plans;
 INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks)
 SELECT 1,id,1,1,'{}','UTC',current_date,'09:00',4 FROM commerce.purchase_plans`)
	// Independent workers listen for committed changes to a schedule or the
	// delivery queue. The hint carries no customer or payment information.
	listener, err := db.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Release()
	if _, err := listener.Exec(t.Context(), "LISTEN merqa_store_work"); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"INSERT INTO commerce.purchase_events(contract_id,version,kind,actor) SELECT id,1,'activated','payments' FROM commerce.purchase_contracts",
		"UPDATE commerce.purchase_contracts SET status='active',next_due_at=now()+interval '4 weeks'",
		"UPDATE commerce.purchase_settings SET notices=true",
		"UPDATE commerce.purchase_plans SET frozen=true",
		"INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap) SELECT id,1,'terms','en',99,0,99 FROM commerce.purchase_contracts; INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,next_check_at) SELECT id,2,next_due_at,1,1,'scheduled',now() FROM commerce.purchase_contracts",
		"UPDATE commerce.purchase_cycles SET next_check_at=now()+interval '1 minute'",
	} {
		run(t, db, stmt)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		hint, err := listener.Conn().WaitForNotification(ctx)
		cancel()
		if err != nil || hint.Channel != "merqa_store_work" || hint.Payload != "" {
			t.Fatalf("%s: got %v, %v", stmt, hint, err)
		}
	}
	if err := Run([]string{"down", "1"}); err == nil {
		t.Fatal("downgrade discarded a customer agreement")
	}
	holds(t, db, "customer agreement preserved", `SELECT count(*)=1 FROM commerce.purchase_contracts`)
}

func TestPurchaseUpgradePreservesOrdinaryRefunds(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 40))
	up(t)
	const replay = `
INSERT INTO commerce.orders(id,number,checkout_id,order_state,funds_state,total_amount,refunded_total,currency,payment_method,paid_at)
 VALUES (313,'MQ-313','bdc9d6d1-dfd7-4fa6-a57a-191c2ab374fa','completed','partially_refunded',40,10,'USD','merqa_stripe',now())
 ON CONFLICT DO NOTHING;
INSERT INTO commerce.order_refunds(id,order_id,ledger_refund_id,kind,provider_reference,amount)
 VALUES (500,313,'597294ae-a472-42f1-ae6d-92a04be129ab','payment','re_before',10)
 ON CONFLICT DO NOTHING;`
	run(t, db, replay)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 41))
	up(t)
	run(t, db, replay)
	holds(t, db, "ordinary checkout and partial refund survive upgrade and replay", `
SELECT count(*)=1 AND sum(r.amount)=10
 FROM commerce.orders o JOIN commerce.order_refunds r ON o.id=r.order_id
 WHERE o.id=313 AND o.checkout_id='bdc9d6d1-dfd7-4fa6-a57a-191c2ab374fa'
 AND o.funds_state='partially_refunded' AND o.refunded_total=10 AND o.total_amount=40
 AND r.provider_reference='re_before' AND r.ledger_refund_id='597294ae-a472-42f1-ae6d-92a04be129ab'`)
	run(t, db, `
INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,kind,provider_reference,amount)
 VALUES (313,gen_random_uuid(),'payment','re_after',30);
UPDATE commerce.orders SET refunded_total=40,funds_state='refunded' WHERE id=313;`)
	run(t, db, replay)
	holds(t, db, "refund remains final without automatic payment authority", `
SELECT count(*)=2 AND sum(r.amount)=40 AND bool_and(o.funds_state='refunded' AND o.refunded_total=40)
 AND NOT EXISTS(SELECT FROM commerce.purchase_contracts)
 AND NOT EXISTS(SELECT FROM commerce.purchase_cycles)
 AND NOT EXISTS(SELECT FROM commerce.recurring_authorizations)
 AND NOT EXISTS(SELECT FROM commerce.recurring_bindings)
 FROM commerce.orders o JOIN commerce.order_refunds r ON o.id=r.order_id WHERE o.id=313`)
}
