package roletest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/schemaversion"
)

// recorder collects what a check reports instead of failing the test, so the test can require
// the check to reject a role file that misses a grant.
type recorder struct {
	testing.TB
	mu       sync.Mutex
	reported []string
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reported = append(r.reported, fmt.Sprintf(format, args...))
}
func (r *recorder) Fatalf(format string, args ...any) { r.Errorf(format, args...); runtime.Goexit() }
func (r *recorder) Fatal(args ...any)                 { r.Errorf("%s", fmt.Sprint(args...)); runtime.Goexit() }

// check runs f with a recorder in its own goroutine (Fatal ends it) and returns what it reported.
func check(t *testing.T, f func(testing.TB)) string {
	r := &recorder{TB: t}
	done := make(chan struct{})
	go func() { defer close(done); f(r) }()
	<-done
	return strings.Join(r.reported, "\n")
}

func requireReported(t *testing.T, reported string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(reported, w) {
			t.Errorf("check did not report %q; it reported:\n%s", w, reported)
		}
	}
}

func roleFile(t *testing.T, grants string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "probe.sql")
	if err := os.WriteFile(path, []byte(grants), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A grant writer must be able to finish even if every other connection
// is waiting for its lock. Exercise both creation and cleanup with one.
func TestCommittedNeedsOneOwnerConnection(t *testing.T) {
	cfg := pgtest.IsolatedPool(t).Config()
	cfg.MaxConns = 1
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	file := roleFile(t, `GRANT USAGE ON SCHEMA :"schema" TO :"role";`)
	var role string
	t.Run("create", func(t *testing.T) {
		pool := Committed(t, db, file, "merqa_single_")
		if err := pool.QueryRow(t.Context(), "SELECT current_user").Scan(&role); err != nil {
			t.Fatal(err)
		}
	})
	var exists bool
	if err := db.QueryRow(t.Context(), "SELECT EXISTS(SELECT FROM pg_roles WHERE rolname=$1)", role).Scan(&exists); err != nil || exists {
		t.Fatalf("role %s after cleanup: exists=%t err=%v", role, exists, err)
	}
}

func TestGrantTimeoutNamesHolder(t *testing.T) {
	defer func(wait string) { lockWait = wait }(lockWait)
	lockWait = "1s"
	db := pgtest.IsolatedPool(t)
	file := roleFile(t, `GRANT USAGE ON SCHEMA :"schema" TO :"role";`)
	holder := Begin(t, db, file, "merqa_holder_")
	reported := check(t, func(waiter testing.TB) {
		Committed(waiter, db, file, "merqa_waiter_")
	})
	requireReported(t, reported, "55P03", "ShareLock", t.Name(), fmt.Sprint(holder.tx.Conn().PgConn().PID()))
}

// Distinct roles still edit the same ACLs. Each worker uses its committed role
// while other workers grant and drop theirs; a probe must coexist with those
// pools and roll back before the committed role is dropped.
func TestConcurrentRoleLifecycles(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	file := roleFile(t, `GRANT USAGE ON SCHEMA :"schema" TO :"role";
GRANT SELECT ON :"schema".stores TO :"role";`)
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			var committed, probe string
			t.Cleanup(func() {
				var remaining []string
				if err := db.QueryRow(context.Background(), `SELECT ARRAY(SELECT rolname::text FROM pg_roles WHERE rolname IN ($1,$2))`, committed, probe).Scan(&remaining); err != nil || len(remaining) != 0 {
					t.Errorf("roles after cleanup: %v (%v)", remaining, err)
				}
			})
			pool := Committed(t, db, file, "merqa_acl_c_")
			p := Begin(t, db, file, "merqa_acl_b_")
			probe = p.Role
			var visible bool
			if err := pool.QueryRow(t.Context(), `SELECT current_user, EXISTS (SELECT FROM pg_roles WHERE rolname=$1)`, probe).Scan(&committed, &visible); err != nil || visible {
				t.Fatalf("probe role visible outside its transaction: %v (%v)", visible, err)
			}
			if err := p.Run(`SELECT name FROM stores LIMIT 0`); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCommerceQueryNeedsItsOwnGrant(t *testing.T) {
	file := roleFile(t, `GRANT SELECT ON :"schema".items TO :"role";`)
	reported := check(t, func(tb testing.TB) {
		GrantsEveryQueriedTable(tb, file, []Query{{"CommerceItems", `SELECT * FROM commerce.items`}}, nil)
	})
	requireReported(t, reported, "commerce.items (used by CommerceItems)")
}

func TestCommerceRolesClassifyEveryRelation(t *testing.T) {
	db := pgtest.Pool(t)
	// Bind the role test binary to the schema head. A reused test DSN
	// alone cannot invalidate Go's cached result after a migration.
	if err := schemaversion.Check(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	for role, refused := range map[string][]string{
		"storefront": {
			"company_catalog_assignments",
			"store_brand_media", "theme_media",
			"swatch_media",
			"stock_restock_pending", "stock_identities",
			"order_line_fulfillment", "order_shipping_sales", "refund_review",
			"metafield_media",
			"media_cleanup",
			"form_versions",
			"digital_product_offers",
			"digital_product_files",
			"digital_item_offers",
			"digital_item_files",
			"catalog_price_receipts",
			"support_wake", "support_records", "support_daily", "support_duty", "support_duty_tokens", "support_waiting",
			"order_attachments",
			"discount_code_batches",
			"form_submissions",
			"shipping_labels",
			"migrator_receipts",
			"payment_reconciliation_runs", "payment_reconciliation_findings",
			"price_intervals", "collection_publications", "stock_commands",
			// The merchant's stock documents, returns and command receipts. (An order's operation receipts take the Storefront's
			// insert of a purchase's conversion context; its own role test refuses every read and change.)
			"stock_documents", "stock_document_lines", "inventory_operation_receipts", "order_returns", "order_return_lines",
			"review_moderation_receipts", "review_media_uploads",
			"extension_usage", "exit_archives", "exit_archive_objects", "privacy_erasures",
			"metaobject_definitions", "custom_field_definitions", "metaobject_entries", "custom_data_commands", "custom_reference_targets", "custom_reference_edges", "custom_text_index",
			"analytics_session_buckets", "analytics_conversions", "product_feed_id_claims", "recovery_generations", "recovery_sessions", "storefront_redirect_receipts", "storefront_redirect_versions"},
		"api": {"stock_identities", "analytics_conversions", "analytics_pending_sessions", "shared_attachments", "price_intervals",
			"review_public_media", "product_feed_id_claims", "option_swatches", "public_metaobject_types"},
		"jobs": {
			"company_catalog_assignments",
			"store_brand_media", "theme_media", "metafield_media", "swatch_media",
			"shared_attachments",
			"payment_reconciliation_runs", "metafield_filter_values",
			"review_public_records", "review_public_media", "public_metaobjects", "public_metaobject_edges", "public_metaobject_types", "option_swatches", "public_metaobject_fields", "custom_reference_edges", "custom_text_index",
			"recovery_sessions", "storefront_redirect_receipts", "translation_search_texts"},
	} {
		t.Run(role, func(t *testing.T) {
			p := Begin(t, db, "../../../../../db/roles/"+role+".sql", "merqa_role_")
			p.Refuses("SELECT session_hash FROM commerce.analytics_pending_sessions", "SELECT session_hash FROM commerce.analytics_conversions")
			denied := map[string]string{"payment_captures": "payments process only", "payment_refunds": "payments process only"}
			refused = append(refused, "payment_grants", "checkout_policy_witnesses", "recurring_bindings", "purchase_attempts")
			if role == "api" {
				refused = append(refused, "recurring_authorizations")
				p.Refuses("SELECT address FROM commerce.purchase_contracts", "SELECT intent FROM commerce.purchase_cycles")
			}
			if role != "jobs" {
				refused = append(refused, "checkout_attempts", "checkout_commands", "checkout_marketing_facts")
				// The shopper's cart is the Storefront's own write.
				if role != "storefront" {
					refused = append(refused, "checkout_cart_commits")
				}
			}
			if role != "jobs" {
				refused = append(refused, "payment_outbox", "payment_outbox_receipts", "payment_refund_work", "jobs_payment_refund_history", "payment_hold_work", "payment_drain_status")
			} else {
				p.Refuses("UPDATE commerce.payment_captures SET window_epoch=1")
				p.Refuses("INSERT INTO commerce.payment_outbox DEFAULT VALUES", "UPDATE commerce.payment_outbox SET business_key='wrong'", "DELETE FROM commerce.payment_outbox")
			}
			if role != "api" {
				refused = append(refused, "order_line_shipping", "support_settings_receipts", "support_capacity_receipts", "support_duty_receipts")
				refused = append(refused, "disputed_orders", "payment_receipt_pairings", "checkout_review_context", "checkout_recovery_suppressions", "checkout_recovery_entries", "payment_grant_status")
				if role != "jobs" {
					refused = append(refused, "payment_capture_history", "payment_refund_history")
				} else {
					p.Refuses("INSERT INTO exit_payment_facts DEFAULT VALUES", "SELECT session_hash FROM store_payment_connections", "UPDATE commerce.payment_capture_history SET captured_minor=1", "DELETE FROM commerce.payment_refund_history")
				}
			} else {
				p.Refuses("DELETE FROM commerce.payment_refund_history", "SELECT intent_digest FROM commerce.payment_refunds", "UPDATE commerce.payment_capture_history SET captured_minor=1", "DELETE FROM commerce.payment_grant_status")
			}
			for _, table := range refused {
				denied[table] = "not consumed by this service"
				p.Refuses("SELECT * FROM commerce." + table)
			}
			p.ClassifiesCommerceTables(denied)
			p.Refuses("UPDATE commerce.stock_movements SET delta=0", "DELETE FROM commerce.stock_movements", "UPDATE commerce.inventory_operation_receipts SET inventory_id=gen_random_uuid()", "DELETE FROM commerce.stock_identities", "UPDATE commerce.stock_owners SET inventory_id=gen_random_uuid()", "DELETE FROM commerce.stock_owners")
			p.Refuses("TRUNCATE commerce.review_records", "ALTER TABLE commerce.review_records ADD COLUMN leaked int")
			// The API's owner routes alone create an erasure request; Jobs alone advances it; nobody deletes one.
			switch role {
			case "jobs":
				p.Refuses("INSERT INTO commerce.privacy_erasures(requested_by,email) VALUES(gen_random_uuid(),'subject@example.test')", "DELETE FROM commerce.privacy_erasures")
			case "api":
				p.Refuses("UPDATE commerce.privacy_erasures SET state='completed'", "UPDATE commerce.privacy_erasures SET email=''", "DELETE FROM commerce.privacy_erasures", "DELETE FROM commerce.exit_archive_objects")
			}
			if role == "jobs" {
				p.Refuses("SELECT cursor FROM migrator_runs", "INSERT INTO commerce.review_moderation_receipts DEFAULT VALUES")
				p.Refuses("INSERT INTO stores(name) VALUES ('offline restore')", "INSERT INTO commerce.conversion_receipts DEFAULT VALUES")
				p.Refuses("SELECT code_hash FROM customer_signin_codes", "SELECT session_hash FROM customer_account_sessions", "SELECT address_hash FROM customer_signin_events", "SELECT token_hash FROM commerce.recovery_generations", "SELECT lease_until FROM commerce.recovery_generations")
				// An erasure deletes account and recovery rows whole; it reads no credential hash and rewrites nothing.
				p.Refuses("SELECT address_hash FROM customer_signin_codes", "SELECT address_hash FROM customer_account_sessions", "SELECT session_hash FROM commerce.recovery_generations",
					"UPDATE customer_account_bindings SET wishlist='{}'", "UPDATE commerce.recovery_generations SET email=''", "DELETE FROM commerce.recovery_sessions")
			}
			if role == "storefront" {
				if err := p.Run("SELECT commerce.catalog_document(),p.price,p.compare_at_price,p.quantity_prices FROM commerce.catalog_price_values p LIMIT 0"); err != nil {
					t.Fatal(err)
				}
				p.Refuses("UPDATE commerce.catalog_settings SET version=gen_random_uuid()", "DELETE FROM commerce.catalog_prices")
				p.Refuses("UPDATE commerce.collection_publications SET published=true", "SELECT revision FROM commerce.collection_publications")
				// An order decrements a balance; the role neither moves, adds nor removes one, and never reads the ledger back.
				p.Refuses("SELECT digest FROM commerce.stock_commands", "UPDATE commerce.stock_balances SET location_id=0", "INSERT INTO commerce.stock_balances DEFAULT VALUES", "DELETE FROM commerce.stock_balances", "SELECT 1 FROM commerce.stock_movements")
			}
			if role == "api" {
				p.Refuses("DELETE FROM commerce.review_public_records", "UPDATE commerce.review_public_records SET body='changed'", "SELECT quote FROM commerce.checkout_cart_commits", "SELECT email FROM commerce.recovery_generations", "SELECT lines FROM commerce.recovery_generations")

			}
		})
	}
}

// The static check names every queried table the file does not mention, and ignores CTEs,
// qualifiers, function calls, locking clauses and string literals.
func TestGrantsEveryQueriedTableNamesTheMissingTable(t *testing.T) {
	file := roleFile(t, `GRANT SELECT ON :"schema".stores TO :"role";`)
	queries := []Query{
		{"Listed", `WITH recent AS (SELECT id FROM stores) SELECT r.id FROM recent r JOIN stores s ON s.id IS DISTINCT FROM r.id FOR UPDATE OF s NOWAIT`},
		{"Literal", `SELECT 'read from the log' FROM stores, unnest('{}'::text[])`},
		{"Missing", `UPDATE themes SET name = 'x' WHERE store_id IN (SELECT id FROM stores)`},
	}
	reported := check(t, func(tb testing.TB) {
		GrantsEveryQueriedTable(tb, file, queries, map[string][]string{"river_job": {"River"}})
	})
	requireReported(t, reported, "themes (used by Missing)", "river_job (used by River)")
	for _, wrong := range []string{"recent", "the ", "unnest", "nowait", " s "} {
		if strings.Contains(reported, wrong) {
			t.Errorf("reported a non-table %q: %s", wrong, reported)
		}
	}
}

// On a schema with a trigger that writes another table and a serial column, a role file granting
// only the written table is rejected for the trigger's table, the sequence, an unclassified table,
// a refusal that is in fact granted, a query it cannot run and a statement it can.
func TestProbeRejectsAFileThatMissesTriggerSequenceAndTableGrants(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	if _, err := db.Exec(ctx, `
CREATE TABLE probe_parent (id serial PRIMARY KEY, name text NOT NULL DEFAULT '');
CREATE TABLE probe_marks (parent int PRIMARY KEY, n int NOT NULL DEFAULT 0);
CREATE TABLE probe_unused (x int);
CREATE TABLE probe_partitioned (x int) PARTITION BY RANGE (x);
CREATE TABLE probe_partition PARTITION OF probe_partitioned FOR VALUES FROM (0) TO (1);
CREATE TABLE probe_partition_denied PARTITION OF probe_partitioned FOR VALUES FROM (1) TO (2);
CREATE FUNCTION probe_mark() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO probe_marks(parent) VALUES (NEW.id) ON CONFLICT (parent) DO UPDATE SET n = probe_marks.n + 1;
 RETURN NULL;
END $$;
CREATE TRIGGER probe_mark AFTER INSERT ON probe_parent FOR EACH ROW EXECUTE FUNCTION probe_mark();
CREATE FUNCTION probe_dynamic() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 -- EXECUTE in a comment is not dynamic SQL
 EXECUTE format('UPDATE %I SET n = n + 1', 'probe_marks');
 RETURN NULL;
END $$;
CREATE TRIGGER probe_dynamic AFTER INSERT ON probe_parent FOR EACH ROW EXECUTE FUNCTION probe_dynamic();`); err != nil {
		t.Fatal(err)
	}
	file := roleFile(t, `GRANT USAGE ON SCHEMA :"schema" TO :"role";
GRANT SELECT, INSERT ON :"schema".probe_parent TO :"role";
GRANT SELECT ON :"schema".probe_partitioned TO :"role";
GRANT SELECT(x) ON :"schema".probe_partition TO :"role";
GRANT SELECT ON :"schema".probe_unused TO :"role";`)
	reported := check(t, func(tb testing.TB) {
		p := Begin(tb, db, file, "pw_roletest_")
		p.RunsEveryQuery([]Query{{"ReadsMarks", `SELECT n FROM probe_marks WHERE parent = $1`}, {"ReadsParent", `SELECT name FROM probe_parent WHERE id = $1`}})
		p.CoversTriggers()
		p.CoversSequences(nil)
		p.ClassifiesEveryTable(map[string]string{"probe_unused": "fixture"})
		p.Refuses(`SELECT 1 FROM probe_parent`, `SELECT 1 FROM probe_marks`)
		p.Refuses(`SELECT x FROM probe_partition_denied`)
	})
	requireReported(t, reported,
		"ReadsMarks as the probe.sql role: ERROR: permission denied for table probe_marks",
		"trigger probe_mark on probe_parent (fired by the role's INSERT) needs INSERT on probe_marks",
		"needs UPDATE on probe_marks", "needs SELECT on probe_marks",
		"trigger probe_dynamic on probe_parent (fired by the role's INSERT) runs dynamic SQL (EXECUTE)",
		"probe.sql needs USAGE ON SEQUENCE probe_parent_id_seq (used by default of probe_parent)",
		"table probe_marks is neither granted in probe.sql nor listed as refused",
		"probe.sql grants something on probe_unused, which the test lists as refused",
		"probe.sql grants direct access to partition probe_partition",
		"SELECT 1 FROM probe_parent: <nil>, want permission denied",
	)
	if strings.Contains(reported, "trigger probe_mark on probe_parent (fired by the role's INSERT) runs dynamic SQL") {
		t.Errorf("a static trigger was reported as dynamic: %s", reported)
	}
	if strings.Contains(reported, "ReadsParent") || strings.Contains(reported, "SELECT 1 FROM probe_marks:") ||
		strings.Contains(reported, "probe_partition_denied") {
		t.Errorf("reported a permitted query or a refused statement: %s", reported)
	}
}
