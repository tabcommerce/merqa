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
