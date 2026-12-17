package roletest

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestPurchaseHistoryReauthorizationAndErasure(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.purchase_plans(product_id,market_id,currency) VALUES(2,'uk','GBP');
 INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms)
 SELECT id,1,4,200,'tracked','terms' FROM commerce.purchase_plans;
 INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status)
 SELECT 222,id,1,1,'{"city":"London"}','Europe/London',current_date,'10:00',4,'active' FROM commerce.purchase_plans;
 INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'terms','en',999,0,999 FROM commerce.purchase_contracts;
 INSERT INTO commerce.recurring_bindings(contract_id,authorization_version,source,merchant,mode,connection_generation,customer_ref,method_ref)
 SELECT id,1,'source','acct','test',1,'cust','method' FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,checkout_id)
 SELECT id,1,now(),1,1,'paid','initial' FROM commerce.purchase_contracts;
 INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,2,'terms','en',1000,0,1000 FROM commerce.purchase_contracts;`)
	check := func(query string, want bool) {
		t.Helper()
		var got bool
		if err := db.QueryRow(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %t want %t: %v", query, got, want, err)
		}
	}
	const renew = `SELECT commerce.reauthorize_purchase(id,2) FROM commerce.purchase_contracts`
	check(renew, false)
	exec(`UPDATE commerce.purchase_contracts SET version=2,authorization_version=2;
 UPDATE commerce.recurring_authorizations SET revoked_at=now() WHERE version=1;`)
	check(renew, true)
	check(renew, false)
	check(`SELECT customer_ref='cust' AND method_ref='method' FROM commerce.recurring_bindings WHERE authorization_version=2`, true)
	exec(`INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,checkout_id)
 SELECT id,2,now(),2,2,'pending','second' FROM commerce.purchase_contracts;
 INSERT INTO commerce.privacy_erasures(requested_by,customer_source_id,customer_id) VALUES(gen_random_uuid(),gen_random_uuid(),222);`)
	check(`SELECT status='active' FROM commerce.purchase_contracts`, true)
	exec(`INSERT INTO commerce.privacy_erasures(requested_by,customer_source_id,customer_id) VALUES(gen_random_uuid(),$1,222)`, store)
	check(`SELECT status='cancelled' AND address='{}' AND next_due_at IS NULL FROM commerce.purchase_contracts`, true)
	check(`SELECT status='skipped' FROM commerce.purchase_cycles WHERE cycle=2`, true)
	check(`SELECT count(*)=1 FROM commerce.purchase_events WHERE kind='cancelled' AND actor='privacy'`, true)
	check(`SELECT bool_and(revoked_at IS NOT NULL) FROM commerce.recurring_authorizations`, true)
	for _, query := range []string{
		"UPDATE commerce.purchase_contracts SET status='active'",
		"UPDATE commerce.purchase_cycles SET checkout_id='new' WHERE cycle=1",
		"UPDATE commerce.purchase_cycles SET status='pending' WHERE cycle=1",
		"UPDATE commerce.recurring_authorizations SET revoked_at=NULL",
	} {
		if _, err := db.Exec(ctx, query); err == nil {
			t.Errorf("permitted %s", query)
		}
	}
}

// Renewal quotes and orders reuse the storefront implementation under the
// worker login. Checking each service's own generated queries misses this path.
func TestJobsRoleRunsRenewalOrderQueries(t *testing.T) {
	p := Begin(t, pgtest.Pool(t), "../../../../../db/roles/jobs.sql", "renewal_jobs_")
	queries := Queries(t, "../../../domain/commerce/catalogstock/queries.sql.go")
	selected := map[string]bool{
		"PurchaseContext": true, "CheckoutPayable": true, "CheckoutSessionPayment": true,
		"InsertOrder": true, "SetOrderNumber": true, "InsertOrderLines": true, "InsertOrderShippingLines": true,
		"InsertOrderFulfillmentPlan": true, "InsertOrderEvent": true, "PublishNativeOrders": true,
	}
	for _, q := range Queries(t, "../../../../../services/storefront/internal/persistence/postgres/sqlc/*.sql.go", "../../../domain/platformevents/internal/eventdb/*.sql.go") {
		if selected[q.Name] {
			queries = append(queries, q)
			delete(selected, q.Name)
		}
	}
	if len(selected) > 0 {
		t.Fatal("missing renewal queries", selected)
	}
	p.RunsEveryQuery(queries)
}

// Feedback arrives as the API role after a notice, possibly after the
// order and its signed intent already exist. It never authorizes a debit.
func TestSuppressionFencesOnlyUnadmittedRenewals(t *testing.T) {
	p := Begin(t, pgtest.Pool(t), "../../../../../db/roles/api.sql", "purchase_feedback_")
	p.Owner(`INSERT INTO commerce.customers(id,email) VALUES (901,' Shopper@example.test '),(902,'other@example.test');
 INSERT INTO commerce.purchase_plans(product_id,market_id,currency) VALUES(1,'home','USD');
 INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms)
 SELECT id,1,4,0,'ground','terms' FROM commerce.purchase_plans;
 INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status)
 SELECT CASE WHEN n=5 THEN 902 ELSE 901 END,id,1,n,'{}','UTC',current_date,'09:00',4,
 CASE WHEN n=1 THEN 'pending' ELSE 'active' END FROM commerce.purchase_plans CROSS JOIN generate_series(1,5) n;
 INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'terms','en',999,0,999 FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status,admitted_at,intent,next_check_at)
 SELECT id,CASE WHEN quantity=1 THEN 1 ELSE 2 END,now(),1,1,
 CASE quantity WHEN 2 THEN 'notified' WHEN 4 THEN 'admitted' ELSE 'pending' END,
 CASE WHEN quantity=4 THEN now() END,'{}',now() FROM commerce.purchase_contracts;`)
	if err := p.Keep(`INSERT INTO email_suppressions(address,reason) VALUES('shopper@example.test','complained'),('old@example.test','bounced')`); err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		var n, events int
		var safe bool
		err := p.QueryRow(`SELECT count(*) FILTER (WHERE c.version=2 AND c.block_reason='notice_suppressed'
 AND y.status='blocked' AND y.next_check_at IS NULL),
 (SELECT count(*) FROM commerce.purchase_events WHERE kind='attention' AND reason='notice_suppressed'),
 bool_and(CASE WHEN c.quantity IN (1,4) THEN c.version=1 AND y.status IN ('pending','admitted') ELSE true END)
 FROM commerce.purchase_contracts c JOIN commerce.purchase_cycles y ON y.contract_id=c.id`).Scan(&n, &events, &safe)
		if err != nil || n != want || events != want || !safe {
			t.Fatalf("blocked %d, events %d, protected %t: %v", n, events, safe, err)
		}
	}
	check(2)
	if err := p.Keep(`UPDATE email_suppressions SET reason='bounced' WHERE address='shopper@example.test';
 UPDATE email_suppressions SET address='other@example.test' WHERE address='old@example.test'`); err != nil {
		t.Fatal(err)
	}
	check(3)
}
