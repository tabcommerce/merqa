package klaviyo

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/appdelivery"
	"tabcommerce.io/platform/pgtest/roletest"
)

func TestI5NativeOrderWithKlaviyoOnly(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	if _, err := s.DB.Exec(ctx, "UPDATE commerce.customers SET accepts_marketing=true; INSERT INTO commerce.orders(id,customer_id,total_amount,currency) VALUES(20,20,12.30,'EUR')"); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return platformevents.Publish(ctx, tx, "order.created", 0, 20) }); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM watermill_platform_events WHERE payload->>'type'='order.created'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("enabled Klaviyo, consenting customer, no custom webhook: native order.created published %d events, want 1", count)
	}
}

func TestNativeOrderFanoutAndReplay(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	if _, err := s.DB.Exec(ctx, `
		INSERT INTO users(id,email,name,password_hash) VALUES ('00000000-0000-0000-0000-000000000001','owner@example.test','Owner','x');
		INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window)
		SELECT gen_random_uuid(),id,'ERP','{orders.read}',sha256('fixture'),now(),now()+interval '1 day',now() FROM users WHERE email='owner@example.test';
		INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at)
		SELECT gen_random_uuid(),user_id,id,'ERP','{order.created}','active',1,'fixture',now(),now() FROM integration_tokens WHERE name='ERP';
		UPDATE commerce.customers SET accepts_marketing=true;
		INSERT INTO commerce.orders(id,customer_id,checkout_id,checkout_marketing_until)
		VALUES(21,20,gen_random_uuid(),null),(22,20,gen_random_uuid(),now()+interval '1 day'),(23,20,null,null)`); err != nil {
		t.Fatal(err)
	}
	sf := roletest.Committed(t, s.DB, "../../../../../db/roles/storefront.sql", "g6_order_")
	if err := pgx.BeginFunc(ctx, sf, func(tx pgx.Tx) error {
		for _, order := range []int64{21, 22, 22} {
			if err := platformevents.QueueProviderOrder(ctx, tx, order); err != nil {
				return err
			}
		}
		return platformevents.Publish(ctx, tx, "order.created", 0, 23, 23)
	}); err != nil {
		t.Fatal(err)
	}
	// Simulate redelivery of both checkout facts by the ledger, and replay both
	// independent consumers. A later grant never admits a rejected checkout.
	if _, err := s.DB.Exec(ctx, `UPDATE commerce.orders SET checkout_marketing_until=now()+interval '1 day' WHERE id=21;
		SELECT commerce.publish_native_order('order.created',id,gen_random_uuid(),now(),'ledger') FROM commerce.orders WHERE checkout_id IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.Query(ctx, `SELECT payload FROM watermill_platform_events`)
	if err != nil {
		t.Fatal(err)
	}
	events, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil || len(events) != 4 {
		t.Fatalf("events %d, error %v", len(events), err)
	}
	hooks := appdelivery.Service{DB: s.DB, Now: time.Now}
	for _, raw := range events {
		for range 2 {
			if err := s.Consume(ctx, raw); err != nil {
				t.Fatal(err)
			}
			if err := hooks.Consume(ctx, raw); err != nil {
				t.Fatal(err)
			}
		}
	}
	var deliveries, jobs, webhooks int
	if err := s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM klaviyo_deliveries),(SELECT count(*) FROM river_job WHERE kind='klaviyo'),(SELECT count(*) FROM app_event_deliveries)`).Scan(&deliveries, &jobs, &webhooks); err != nil || deliveries != 2 || jobs != 2 || webhooks != 3 {
		t.Fatalf("marketing=%d jobs=%d webhooks=%d: %v", deliveries, jobs, webhooks, err)
	}
}

func TestNativeOrderAdmissionRollsBackWithTransaction(t *testing.T) {
	s := fixture(t)
	ctx := t.Context()
	if _, err := s.DB.Exec(ctx, `UPDATE commerce.customers SET accepts_marketing=true;
		INSERT INTO commerce.orders(id,customer_id,source) VALUES(20,20,'admin')`); err != nil {
		t.Fatal(err)
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := platformevents.Publish(ctx, tx, "order.paid", 0, 20); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM klaviyo_deliveries`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("in-transaction rows %d: %v", count, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM klaviyo_deliveries)+(SELECT count(*) FROM watermill_platform_events)`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback produced %d rows: %v", count, err)
	}
}
