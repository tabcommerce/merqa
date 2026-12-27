// The Storefront's least-privilege database role (db/roles/storefront.sql, audit R8 PLT-11) is
// checked against every query the Storefront runs.
package postgres_test

import (
	"testing"

	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

const roleFile = "../../../../../db/roles/storefront.sql"

// queryFiles are the generated query files to check: the service's own and the usage ledger's.
var queryFiles = []string{"sqlc/*.sql.go", "../../../../../packages/go/domain/commerce/catalogstock/queries.sql.go", "../../../../../packages/go/domain/platformevents/internal/eventdb/*.sql.go",
	"../../../../../packages/go/domain/placements/internal/placementdb/storefront.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/support.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/erase.sql.go",
}

func TestStorefrontRoleGrantsEveryQueriedTable(t *testing.T) {
	roletest.GrantsEveryQueriedTable(t, roleFile, roletest.Queries(t, queryFiles...), map[string][]string{"watermill_" + eventbus.Topic: {"eventbus.PublishTx"}})
}

// Every Storefront query runs as the role (EXPLAIN checks privileges like execution does), and the
// role is refused everything a public-facing renderer must never reach.
func TestStorefrontRoleCannotReadAccountsOrSecrets(t *testing.T) {
	p := roletest.Begin(t, pgtest.Pool(t), roleFile, "pw_storefront_test_")
	p.Owner("INSERT INTO stores(name) VALUES('funnel role probe')")
	p.Owner("INSERT INTO meta_conversion_settings(pixel_id,sealed_token,enabled,state) VALUES('42','x',true,'active')")
	var admitted bool
	if err := p.QueryRow("SELECT meta_funnel_enqueue('event','visitor',1,'{}')").Scan(&admitted); err != nil || !admitted {
		t.Fatalf("enqueue as storefront: %t, %v", admitted, err)
	}
	p.RunsEveryQuery(roletest.Queries(t, queryFiles...))
	// The catalog is read, never written; an order is placed and cancelled, never removed; the stock
	// ledger is written, never read back.
	for _, table := range []string{"commerce.products", "commerce.product_variants", "commerce.collections", "commerce.content_entries", "commerce.store_settings", "commerce.tax_rates", "commerce.discounts", "commerce.discount_codes"} {
		if err := p.Run("SELECT * FROM " + table + " LIMIT 0"); err != nil {
			t.Fatalf("read %s as storefront: %v", table, err)
		}
		p.Refuses("INSERT INTO "+table+" DEFAULT VALUES", "UPDATE "+table+" SET id=0", "DELETE FROM "+table)
	}
	// The shared order and customer tables are updated by column: a shopper never rewrites the merchant's
	// tags, note or metadata, an order's money, funds state or addresses, or a line's quantity or price.
	p.Refuses(`INSERT INTO commerce.customers(email,discount_subject_id) VALUES('buyer@example.test',gen_random_uuid())`,
		`UPDATE commerce.customers SET discount_subject_id=gen_random_uuid()`,
		`UPDATE commerce.discount_redemptions SET subject_id=gen_random_uuid()`,
		`UPDATE commerce.discount_redemptions SET quota_review=false`,
		`UPDATE commerce.customers SET tags='["vip"]'`, `UPDATE commerce.customers SET note='x'`, `UPDATE commerce.customers SET metadata='{}'`,
		`UPDATE commerce.customers SET phone='1'`, `UPDATE commerce.customers SET id=NULL`,
		`UPDATE commerce.customer_addresses SET customer_id=0`, `UPDATE commerce.customer_addresses SET kind='billing'`,
		`UPDATE commerce.orders SET funds_state='paid'`, `UPDATE commerce.orders SET total_amount=0`, `UPDATE commerce.orders SET refunded_total=0`,
		`UPDATE commerce.orders SET customer_id=0`, `UPDATE commerce.orders SET billing_address='{}'`, `UPDATE commerce.orders SET paid_at=now()`,
		`UPDATE commerce.orders SET fulfillment_holds='{}'`, `UPDATE commerce.order_lines SET quantity=0`, `UPDATE commerce.order_lines SET total_net=0`,
		`UPDATE commerce.order_refund_allocations SET quantity=0`)
	for _, allowed := range []string{
		`UPDATE commerce.customers SET first_name='a',last_name='b',email='c',accepts_marketing=true,default_billing_address_id=NULL,default_shipping_address_id=NULL,version=version+1,updated_at=now() WHERE false`,
		`UPDATE commerce.customer_addresses SET first_name='a',last_name='b',company='c',address1='d',address2='e',city='f',state='g',postcode='h',country_code='US',phone='1',updated_at=now() WHERE false`,
		`UPDATE commerce.orders SET number='1',order_state='cancelled',stock_state='released',payment_method='cod',payment_method_title='Cash',cancelled_at=now(),version=version+1,updated_at=now() WHERE false`,
		`UPDATE commerce.order_lines SET deducted_qty=0 WHERE false`,
	} {
		if err := p.Run(allowed); err != nil {
			t.Fatalf("%s as storefront: %v", allowed, err)
		}
	}
	p.Refuses(`DELETE FROM commerce.orders`, `DELETE FROM commerce.order_lines`, `DELETE FROM commerce.customers`, `UPDATE commerce.order_notes SET id=NULL`,
		`UPDATE commerce.order_fulfillments SET id=NULL`, `INSERT INTO commerce.order_refunds DEFAULT VALUES`,
		`SELECT 1 FROM commerce.stock_movements`, `DELETE FROM commerce.stock_balances`, `UPDATE commerce.stock_balances SET location_id=0`,
		`INSERT INTO commerce.stock_balances DEFAULT VALUES`, `UPDATE commerce.review_records SET verified=true`, `DELETE FROM commerce.review_records`)
	// An order's conversion context is written once and is Jobs' to read: never read back, changed or annotated here.
	p.Refuses(`SELECT 1 FROM commerce.order_operation_receipts`, `UPDATE commerce.order_operation_receipts SET status='completed'`, `DELETE FROM commerce.order_operation_receipts`,
		`INSERT INTO commerce.order_operation_receipts(order_id,intent_key,review_note) VALUES(1,gen_random_uuid(),'x')`)
	p.Refuses(
		`SELECT * FROM commerce.native_field_definitions`, `SELECT * FROM commerce.native_metafield_documents`,
		`SELECT sealed_token FROM meta_conversion_settings`, `SELECT pixel_id FROM meta_conversion_settings`, `SELECT test_event_code FROM meta_conversion_settings`, `SELECT state FROM meta_conversion_settings`, `SELECT 1 FROM meta_conversion_deliveries`,
		`SELECT 1 FROM users`, `SELECT 1 FROM sessions`, `SELECT 1 FROM memberships`, `SELECT 1 FROM audit_events`,
		// A key rotation's pending set and the outbound secret it replaced (migration 000125): API and Jobs only,
		// the pending storefront secret included (Storefront picks it up once it is promoted to storefront_secret).
		`SELECT admin_key FROM review_settings`,
		// Custom applications' sealed destinations and billing are read only through the app_event_* views.
		`SELECT 1 FROM application_installations`, `SELECT config FROM application_installations`,
		`SELECT token_hash FROM external_app_online_access`, `SELECT actor_id FROM commerce.support_settings_receipts`, `SELECT draft FROM external_app_placements`, `SELECT previous FROM external_app_releases`,
		`SELECT target FROM commerce.support_wake`, `UPDATE commerce.support_wake SET dirty = true`,
		`SELECT 1 FROM billing_entitlement_observations`, `SELECT 1 FROM integration_tokens`,
		`INSERT INTO memberships(user_id,role) VALUES (gen_random_uuid(),'owner')`,
		`UPDATE stores SET name='x'`, `DELETE FROM themes`, `CREATE TABLE pw_storefront_probe(x int)`,
		// One-click unsubscribes: the role inserts kind, token_hash and sealed, and reads kind,
		// token_hash and state (the duplicate check and the cap); never the credential or any other column, never a
		// chosen state, attempt count or timestamp, never an update or delete; no River jobs.
		`SELECT * FROM product_feed_links`, `SELECT sealed FROM oneclick_unsubscribes`, `SELECT next_attempt_at FROM oneclick_unsubscribes`, `SELECT * FROM oneclick_unsubscribes`,
		`UPDATE oneclick_unsubscribes SET state='done'`, `DELETE FROM oneclick_unsubscribes`,
		`INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed,state) VALUES ('reviews',sha256('x'),'\x','done')`,
		`INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed,next_attempt_at) VALUES ('reviews',sha256('x'),'\x',now()-interval '1 day')`,
		`INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed,created_at) VALUES ('reviews',sha256('x'),'\x',now()-interval '200 days')`,
		`INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed,first_attempt_at,bridge_attempts,attempts) VALUES ('reviews',sha256('x'),'\x',now(),1,1)`,
		// Jobs' key directory is read, never written.
		`INSERT INTO sealing_key_directory(service,public_keys) VALUES ('jobs',sha256('x'))`, `UPDATE sealing_key_directory SET public_keys=sha256('x')`, `DELETE FROM sealing_key_directory`,
		`INSERT INTO river_job(kind,args,max_attempts) VALUES ('notification_email','{}',1)`, `SELECT 1 FROM river_job`,
	)
}
