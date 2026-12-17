package purchases

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

func purchaseHistory(t *testing.T) (*pgxpool.Pool, *Service) {
	t.Helper()
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `
INSERT INTO commerce.products(id,title,slug,status,product_kind,regular_price,manage_stock,sku)
 VALUES(801,'Food','food','active','simple',39.99,true,'FOOD');
INSERT INTO commerce.purchase_plans(product_id,market_id,currency) VALUES(801,'us','USD');
INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms)
 SELECT id,1,4,1000,'standard','terms' FROM commerce.purchase_plans;
INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status)
 SELECT n,id,1,1,'{"street":"private street"}','UTC',current_date,'09:00',4,
 CASE WHEN n=1 THEN 'cancelled' WHEN n=2 THEN 'paused' ELSE 'active' END
 FROM commerce.purchase_plans CROSS JOIN generate_series(1,10) n;
INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'private consent','en',3599,500,4099 FROM commerce.purchase_contracts;
INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,order_id,quote)
 SELECT id,1,now()-interval '68 days',1,1,'paid',100+customer_id,
 jsonb_build_object('first_due_at',now()-CASE WHEN customer_id=8 THEN interval '2 days' ELSE interval '40 days' END,
 'second_due_at',now()+CASE WHEN customer_id=8 THEN interval '26 days' ELSE interval '-12 days' END)
 FROM commerce.purchase_contracts;
INSERT INTO commerce.purchase_events(contract_id,version,cycle,kind,actor)
 SELECT id,1,1,'activated','payments' FROM commerce.purchase_contracts WHERE customer_id<>9;`); err != nil {
		t.Fatal(err)
	}
	return db, New(roletest.Committed(t, db, "../../../../../db/roles/api.sql", "history_"))
}

func TestRenewalCohortsKeepOriginalDenominators(t *testing.T) {
	ctx := t.Context()
	db, svc := purchaseHistory(t)
	// 1 cancelled, 2 paused, 3 skipped then renewed, 4 failed. 5 and 6
	// were refunded partially and in full. 7 completed too late. 8 is
	// still observing. 9 never activated, so it belongs to neither window.
	// 10 deferred cycle two until after both original observation windows.
	if _, err := db.Exec(ctx, `
INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,order_id)
 SELECT id,2,now()-interval '40 days',1,1,
 CASE customer_id WHEN 3 THEN 'skipped' WHEN 4 THEN 'failed' ELSE 'paid' END,
 CASE WHEN customer_id>=5 THEN 200+customer_id END
 FROM commerce.purchase_contracts WHERE customer_id BETWEEN 3 AND 7;
INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,order_id)
 SELECT id,3,now()-interval '12 days',1,1,'paid',303 FROM commerce.purchase_contracts WHERE customer_id=3;
INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,next_check_at)
 SELECT id,2,now()+interval '7 days',1,1,'scheduled',now()+interval '3 days' FROM commerce.purchase_contracts WHERE customer_id=10;
INSERT INTO commerce.orders(id,order_state,funds_state,total_amount,refunded_total,completed_at) VALUES
 (205,'completed','partially_refunded',40,5,now()-interval '39 days'),
 (206,'completed','refunded',40,40,now()-interval '39 days'),
 (207,'completed','paid',40,0,now()-interval '30 days'),
 (303,'completed','paid',40,0,now()-interval '11 days');`); err != nil {
		t.Fatal(err)
	}
	check := func(first int64) {
		t.Helper()
		w, err := svc.Workspace(ctx, 0)
		want := []PurchaseCohort{
			{Product: 801, Round: 1, Mature: 8, Observing: 1, Fulfilled: first},
			{Product: 801, Round: 2, Mature: 8, Observing: 1, Fulfilled: 1},
		}
		if err != nil || len(w.Cohorts) != 2 || w.Cohorts[0] != want[0] || w.Cohorts[1] != want[1] {
			t.Fatalf("cohorts %+v, want %+v, error %v", w.Cohorts, want, err)
		}
	}
	check(1)
	if _, err := db.Exec(ctx, `UPDATE commerce.orders SET refunded_total=40,funds_state='refunded' WHERE id=205`); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestErasureKeepsInFlightHistoryPrivate(t *testing.T) {
	ctx := t.Context()
	db, svc := purchaseHistory(t)
	if _, err := db.Exec(ctx, `
UPDATE commerce.purchase_settings SET extensions=true;
INSERT INTO commerce.recurring_bindings(contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref)
 SELECT id,1,'native','acct','test',1,'cus_private','pm_private' FROM commerce.purchase_contracts WHERE customer_id=3;
INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,admitted_at,intent,notice_receipt)
 SELECT id,2,now(),1,1,'admitted',now(),'{"client_secret":"pi_fixture_secret_sample"}','private receipt'
 FROM commerce.purchase_contracts WHERE customer_id=3;
INSERT INTO commerce.purchase_attempts(contract_id,cycle,attempt,provider_ref,status,admitted_at)
 SELECT id,2,1,'pi_private','admitted',now() FROM commerce.purchase_contracts WHERE customer_id=3;
INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,intent,next_check_at)
 SELECT id,3,now()+interval '4 weeks',1,1,'scheduled','{"client_secret":"pi_future_secret_sample"}',now()
 FROM commerce.purchase_contracts WHERE customer_id=3;`); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := db.QueryRow(ctx, `SELECT id FROM commerce.purchase_contracts WHERE customer_id=3`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	check := func(status string) {
		t.Helper()
		summary, err := svc.Read(ctx, id)
		if err != nil || summary.Status != status {
			t.Fatal(status, err)
		}
		w, err := svc.Workspace(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal([]any{summary, w})
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{"private", "client_secret", "_secret_sample"} {
			if bytes.Contains(body, []byte(marker)) {
				t.Fatalf("private data in contract response: %q", marker)
			}
		}
	}
	check("active")
	if _, err := db.Exec(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,customer_source_id,customer_id)
 SELECT gen_random_uuid(),store_id,3 FROM public.store_identity`); err != nil {
		t.Fatal(err)
	}
	check("cancelled")
	var ok bool
	if err := db.QueryRow(ctx, `
SELECT c.address='{}' AND c.next_due_at IS NULL AND a.revoked_at IS NOT NULL
 AND EXISTS(SELECT FROM commerce.purchase_cycles y JOIN commerce.purchase_attempts p USING(contract_id,cycle)
  WHERE y.contract_id=c.id AND y.cycle=2 AND y.status='admitted' AND y.admitted_at IS NOT NULL AND p.provider_ref='pi_private')
 AND EXISTS(SELECT FROM commerce.purchase_cycles y WHERE y.contract_id=c.id AND y.cycle=3
  AND y.status='skipped' AND y.intent IS NULL AND y.next_check_at IS NULL)
 AND NOT EXISTS(SELECT FROM commerce.purchase_events e WHERE e.contract_id=c.id AND e.mail_done_at IS NULL)
 AND EXISTS(SELECT FROM commerce.purchase_events e WHERE e.contract_id=c.id AND e.kind='cancelled' AND e.actor='privacy')
 FROM commerce.purchase_contracts c JOIN commerce.recurring_authorizations a ON a.contract_id=c.id WHERE c.id=$1`, id).Scan(&ok); err != nil || !ok {
		t.Fatal("missing erasure boundary or trace", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks)
 SELECT 3,id,1,1,'{}','UTC',current_date,'09:00',4 FROM commerce.purchase_plans`); err == nil {
		t.Fatal("enrolled during erasure")
	}
}
