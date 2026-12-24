// The API's least-privilege database role (db/roles/api.sql, audit R8 PLT-11) is checked against
// every query the API runs, the triggers its writes fire and the tables it must never reach.
package postgres_test

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"tabcommerce.io/api/testdata/nativeorder"
	notifications "tabcommerce.io/domain/notifications"
	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

const apiRoleFile = "../../../../../db/roles/api.sql"

// apiQueryFiles are the generated query files the API runs as its role.
var apiQueryFiles = []string{"sqlc/*.sql.go", "../../../../../packages/go/domain/commerce/catalogstock/queries.sql.go", "../../../../../packages/go/domain/platformevents/internal/eventdb/*.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/support.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/inbox.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/duty.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/capacity.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/operations.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/settings.sql.go",
	"../../../../../packages/go/domain/placements/internal/placementdb/*.sql.go",
	"../../../../../packages/go/domain/supportwake/internal/wakedb/wake.sql.go",
	"../../../../../packages/go/domain/supportwake/internal/wakedb/subscriptions.sql.go",
}

// notAPIQueries are generated queries another process runs under its own role, by name, with
// that process.
var notAPIQueries = map[string]string{
	"LockStockBalances": "Storefront locks inventory when submitting an order",
	// The control plane's key is set from the command line, never by the serving process.
	"PutHostSSOKey": "merqa-server store init, as the database owner", "DeleteHostSSOKey": "merqa-server store init, as the database owner",
}

// apiRefusedTables are the tables the API role gets no privilege on, each with its owner.
var apiRefusedTables = map[string]string{
	"customer_signin_events":            "Storefront authentication throttles",
	"customer_signin_codes":             "Storefront credentials",
	"customer_account_sessions":         "Storefront credentials",
	"consent_minute_budget":             "Storefront-only per-store interaction allowance",
	"expired_unverified_signups":        "Jobs signup retention view",
	"meta_funnel_intake":                "Storefront intake view",
	"meta_funnel_receipts":              "Storefront and Jobs delivery deduplication",
	"event_receipts":                    "Storefront intake",
	"storefront_challenge_nonces":       "Storefront",
	"session_buffer":                    "Storefront counters, Jobs flush",
	"sealing_key_directory":             "Jobs publishes its sealing public keys for the Storefront",
	"event_consumptions":                "Jobs consumers",
	"billing_entitlement_observations":  "Jobs billing reconcile",
	"runtime_manifest_files":            "Jobs regional publisher",
	"runtime_manifests":                 "Jobs regional publisher",
	"theme_body_references":             "Jobs theme GC view",
	"exit_payment_facts":                "Jobs export and offline archive restore",
	"theme_exit_provenance":             "Jobs export and offline archive restore",
	"river_leader":                      "Jobs' River client",
	"river_migration":                   "db-migrator",
	"river_notification":                "River (unused with pgx)",
	"river_queue":                       "Jobs' River client",
	"watermill_offsets_platform_events": "Jobs consumers",
}

func apiQueries(t *testing.T) []roletest.Query {
	return roletest.Without(t, roletest.Queries(t, apiQueryFiles...), notAPIQueries)
}

func TestAPIRoleGrantsEveryQueriedTable(t *testing.T) {
	roletest.GrantsEveryQueriedTable(t, apiRoleFile, apiQueries(t), map[string][]string{"river_job": {"notifications.Service.enqueue", "ops.Service.queueReplays"},
		"watermill_platform_events": {"eventbus.Messages", "orders.Service.markPaid"}})
}

// Every API query runs as the role (EXPLAIN checks privileges like execution does); the writes'
// triggers and sequences are covered; every table is granted or refused on purpose; and the role
// can neither change the schema nor reach what it has no business with.
func TestAPIRoleRunsEveryQueryAndNothingElse(t *testing.T) {
	queries := apiQueries(t)
	p := roletest.Begin(t, pgtest.Pool(t), apiRoleFile, "pw_api_test_")
	p.RunsEveryQuery(queries)
	p.CoversTriggers()
	p.CoversSequences(queries)
	p.ClassifiesEveryTable(apiRefusedTables)
	if err := p.Run("SELECT version, dirty FROM schema_migrations"); err != nil {
		t.Fatal(err)
	}
	p.Refuses("UPDATE schema_migrations SET dirty=false", "DELETE FROM schema_migrations", "INSERT INTO schema_migrations(version,dirty) VALUES(99,false)")

	// An order's first payment publishes its conversion as the role: the insert and its offset sequence.
	if err := p.Run(`INSERT INTO watermill_platform_events(uuid,payload,metadata,transaction_id) VALUES ('x','{}','{}',pg_current_xact_id())`); err != nil {
		t.Fatalf("publish an event as the API role: %v", err)
	}
	p.Refuses(
		`INSERT INTO meta_conversion_deliveries(order_id,event_time) VALUES(1,now())`,
		// No DDL, no ownership, no role changes.
		`CREATE TABLE pw_api_probe(x int)`, `CREATE TABLE public.pw_api_probe(x int)`, `CREATE SCHEMA pw_api_probe`,
		`CREATE FUNCTION pw_api_probe() RETURNS int LANGUAGE sql AS 'SELECT 1'`, `CREATE INDEX ON stores(name)`,
		`ALTER TABLE stores ADD COLUMN pw_api_probe int`, `ALTER TABLE users DISABLE TRIGGER ALL`, `DROP TABLE themes`,
		`TRUNCATE audit_events`, `TRUNCATE sessions`, `REINDEX TABLE river_job`, `CREATE ROLE pw_api_probe`,
		// Other services' tables.
		`SELECT 1 FROM event_receipts`, `SELECT 1 FROM session_buffer`, `SELECT 1 FROM sealing_key_directory`, `SELECT 1 FROM runtime_manifests`, `SELECT 1 FROM river_queue`,
		// The event log takes the API's order.conversion (an order's first payment recorded in the Admin) and is
		// otherwise read; the quarantine is read, and Jobs writes it (the API marks a queued replay).
		`UPDATE watermill_platform_events SET payload='{}'`,
		// A buyer's review opt-out is read by its token hash; the sealed request is the Storefront's and Jobs'.
		`SELECT * FROM customer_account_bindings`, `DELETE FROM customer_account_bindings`, `SELECT sealed FROM oneclick_unsubscribes`, `SELECT id FROM oneclick_unsubscribes`, `DELETE FROM oneclick_unsubscribes`, `UPDATE oneclick_unsubscribes SET state='refused'`,
		`INSERT INTO oneclick_unsubscribes(kind,token_hash,sealed) VALUES ('reviews','\x00','\x00')`,
		`DELETE FROM watermill_platform_events`, `DELETE FROM event_quarantine`, `UPDATE event_quarantine SET error='x'`,

		// The key Merqa Host sign-in trusts is read, never written; a spent ticket id is never forgotten here (host-sso.md).
		`INSERT INTO host_sso_keys(public_key) VALUES (decode(repeat('00',32),'hex'))`, `UPDATE host_sso_keys SET public_key=decode(repeat('00',32),'hex')`, `DELETE FROM host_sso_keys`,
		`DELETE FROM host_sso_tickets`, `UPDATE host_sso_tickets SET jti=jti || 'x'`,
		// The theme storage phase is read, never written.
		`UPDATE theme_storage_control SET phase='legacy'`,
		// River: insert only; Jobs works, retries and deletes jobs.
		`UPDATE river_job SET state='available'`, `DELETE FROM river_job`,
	)
}

func TestRolesGrantOnlyRetainedObjects(t *testing.T) {
	p := roletest.Begin(t, pgtest.Pool(t), apiRoleFile, "pw_api_test_")
	if err := p.Run("SELECT definition FROM commerce.discounts"); err != nil {
		t.Fatal(err)
	}
}

func TestAPIRoleWritesCommerceSearchProjections(t *testing.T) {
	p := roletest.Begin(t, pgtest.Pool(t), apiRoleFile, "pw_api_test_")
	store, source := uuid.New(), uuid.New()
	p.Owner("INSERT INTO store_identity(store_id) VALUES($1)", store)
	p.Owner("INSERT INTO stores(name) VALUES('search role probe')")
	write := func(sql string, args ...any) {
		t.Helper()
		if err := p.Keep(sql, args...); err != nil {
			t.Fatalf("%s as the API role: %v", sql, err)
		}
	}
	check := func(sql string, args ...any) {
		t.Helper()
		var ok bool
		if err := p.QueryRow(sql, args...).Scan(&ok); err != nil || !ok {
			t.Fatalf("%s as the API role: %t, %v", sql, ok, err)
		}
	}
	// The projection's triggers run with their owner's rights: the role writes the masters only.
	write(`INSERT INTO commerce.products(id,title,slug,status,product_kind,short_description,sku)
		VALUES (10,'Tea &amp; Honey','tea-honey','active','variable','<p>Green tea</p>','TEA-1')`)
	write(`INSERT INTO commerce.product_variants(id,product_id,title,sku,status,position) VALUES (11,10,'Tin','TEA-TIN','publish',1),(12,10,'Bag','TEA-BAG','private',2)`)
	check(`SELECT title_lower='tea & honey' AND summary_lower='green tea' AND sku_lower=E'tea-1\ntea-tin'
		FROM commerce.translation_search_texts WHERE product_id=10 AND market_id='' AND locale=''`)
	write(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
		SELECT $1,'product',10,'','fr',field,value,repeat('a',64),gen_random_uuid()
		FROM (VALUES ('title','Thé &amp; Miel'),('short_description','<p>Thé vert</p>'),('description','<p>Corps</p>'),('slug','the-vert')) AS fields(field,value)`, source)
	check(`SELECT title_lower='thé & miel' AND summary_lower='thé vert' AND sku_lower IS NULL
		FROM commerce.translation_search_texts WHERE product_id=10 AND market_id='' AND locale='fr'`)
	write(`UPDATE commerce.translation_fields SET value='<b>Tisane</b>' WHERE source_id=$1 AND field='title'`, source)
	check(`SELECT title_lower='tisane' AND summary_lower='thé vert' FROM commerce.translation_search_texts WHERE product_id=10 AND locale='fr'`)
	write(`DELETE FROM commerce.translation_fields WHERE source_id=$1 AND field='title'`, source)
	check(`SELECT coalesce(title_lower,'')='' AND summary_lower='thé vert'
		FROM commerce.translation_search_texts WHERE product_id=10 AND locale='fr'`)
	write(`DELETE FROM commerce.translation_fields WHERE source_id=$1 AND field='short_description'`, source)
	check(`SELECT NOT EXISTS(SELECT FROM commerce.translation_search_texts WHERE product_id=10 AND locale='fr')`)
	write(`UPDATE commerce.products SET title='Tea', sku=NULL WHERE id=10`)
	write(`UPDATE commerce.product_variants SET status='publish' WHERE id=12`)
	check(`SELECT title_lower='tea' AND sku_lower=E'tea-tin\ntea-bag' FROM commerce.translation_search_texts WHERE product_id=10 AND locale=''`)
	p.Refuses(`INSERT INTO commerce.translation_search_texts(product_id,market_id,locale) VALUES (10,'','de')`,
		`UPDATE commerce.translation_search_texts SET title_lower='x'`, `DELETE FROM commerce.translation_search_texts`,
		`SELECT commerce.project_product_search_skus('{10}')`)

	// A product's and a variant's metafield documents leave with their owner; the role itself cannot delete one.
	write(`INSERT INTO commerce.native_metafield_documents(id,source_id,owner_type,owner_id,values_json) VALUES
		(901,$1,'product',10,'{"custom":{"origin":"cn"}}'),(902,$1,'variant',11,'{"custom":{"tin":"round"}}'),
		(903,$1,'variant',12,'{"custom":{"bag":"paper"}}'),(904,$1,'shop',0,'{"custom":{"motto":"kept"}}')`, store)
	p.Refuses(`DELETE FROM commerce.native_metafield_documents`)
	write(`DELETE FROM commerce.product_variants WHERE id=12`)
	check(`SELECT array_agg(id ORDER BY id)=ARRAY[901,902,904]::bigint[] FROM commerce.native_metafield_documents`)
	write(`DELETE FROM commerce.products WHERE id=10`)
	check(`SELECT array_agg(id ORDER BY id)=ARRAY[904]::bigint[] FROM commerce.native_metafield_documents`)
	check(`SELECT NOT EXISTS(SELECT FROM commerce.translation_search_texts WHERE product_id=10)`)
}

// EXPLAIN does not fire triggers or run functions: these writes do, as the role, through the paths
// the API takes (create a store, place it on a node, add its domain and connection, pause it,
// publish a theme with files, add an in-place origin, rename a domain, take advisory locks, notify
// a theme change, delete the store).
func TestAPIRoleWritesFireTheirTriggers(t *testing.T) {
	p := roletest.Begin(t, pgtest.Pool(t), apiRoleFile, "pw_api_test_")
	var theme uuid.UUID
	store := uuid.New()
	p.Owner("INSERT INTO store_identity(store_id) VALUES($1)", store)
	if err := p.QueryRow(`INSERT INTO stores(name) VALUES('role') RETURNING (SELECT store_id FROM store_identity)`).Scan(&store); err != nil {
		t.Fatalf("create store as the API role: %v", err)
	}
	host := "role-" + uuid.NewString()[:8] + ".example.test"
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO notification_template_texts(key,language,subject,html) VALUES('customer_invoice','ja','subject','body')`, nil},
		{`DELETE FROM notification_template_texts WHERE true`, nil},
		{`INSERT INTO regional_assignments(singleton) VALUES(true)`, nil},
		{`INSERT INTO domains(host,kind) VALUES($1,'platform')`, []any{host}},

		{`UPDATE stores SET edge_paused=true WHERE singleton`, nil},
		{`INSERT INTO review_settings(admin_key,storefront_key) VALUES(sha256('a'),sha256('s'))`, nil},
		{`INSERT INTO custom_domains(host,token) VALUES($1,'token')`, []any{"shop-" + host}},
		{`INSERT INTO inplace_origins(host,source_url,origin_ip,media_base,renewal,original_dns,connection_updated_at) VALUES($1,'https://shop.example.test','192.0.2.1','https://shop.example.test','http','{}',now())`, []any{"shop-" + host}},
		{`UPDATE domains SET host=$1 WHERE true`, []any{"renamed-" + host}},
	} {
		if err := p.Keep(step.sql, step.args...); err != nil {
			t.Fatalf("%s as the API role: %v", step.sql, err)
		}
	}
	if err := p.QueryRow(`INSERT INTO themes(name,role) VALUES('role','main') RETURNING id`).Scan(&theme); err != nil {
		t.Fatalf("create main theme as the API role: %v", err)
	}
	if err := p.Keep(`INSERT INTO theme_files(theme_id,path,sha256,size) SELECT $1,p,sha256(p::bytea),1 FROM unnest($2::text[]) p
		ON CONFLICT (theme_id,path) DO UPDATE SET sha256=excluded.sha256,size=excluded.size`, theme, []string{"layout/theme.liquid", "templates/index.json"}); err != nil {
		t.Fatalf("save theme files as the API role: %v", err)
	}
	if err := p.Keep(`UPDATE themes SET version=version+1 WHERE id=$1`, theme); err != nil {
		t.Fatalf("publish a theme version as the API role: %v", err)
	}
	// Functions EXPLAIN does not run: advisory locks, theme change notifications.
	for _, sql := range []string{`SELECT pg_advisory_xact_lock(1464819714)`, `SELECT pg_try_advisory_xact_lock(hashtextextended('custom-domain:x',0))`,
		`SELECT pg_advisory_lock(hashtext('billing_catalog_sync')), pg_advisory_unlock(hashtext('billing_catalog_sync'))`, `SELECT pg_notify('theme_changed', 'x')`} {
		if err := p.Keep(sql); err != nil {
			t.Fatalf("%s as the API role: %v", sql, err)
		}
	}
	if err := p.Keep(`DELETE FROM custom_domains WHERE true`); err != nil {
		t.Fatalf("remove the custom domain as the API role: %v", err)
	}
	if err := p.Keep(`DELETE FROM stores WHERE singleton`); err != nil {
		t.Fatalf("delete store as the API role: %v", err)
	}
}

// The API inserts River jobs (notification e-mails, operators' unique event replays) in its own
// transactions; River's insert needs the job table, its sequence and nothing of the queue machinery.
// The Ops console reads the event log by message ID.
func TestAPIRoleInsertsRiverJobs(t *testing.T) {
	owner := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx := context.Background()
	if err := riverqueue.Migrate(ctx, owner, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, owner, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	db := roletest.Committed(t, owner, apiRoleFile, "pw_api_test_")
	queue, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	args := notifications.JobArgs{StoreID: uuid.New(), EventID: uuid.New()}
	if _, err := queue.InsertTx(ctx, tx, args, &river.InsertOpts{Queue: "notifications", MaxAttempts: 25}); err != nil {
		t.Fatalf("River insert as the API role: %v", err)
	}
	replay := river.InsertManyParams{Args: platformevents.ReplayArgs{Consumer: "apps", EventID: uuid.NewString()}, InsertOpts: &river.InsertOpts{Queue: platformevents.ReplayQueue,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}}
	for range 2 {
		if _, err := queue.InsertManyTx(ctx, tx, []river.InsertManyParams{replay}); err != nil {
			t.Fatalf("unique River insert as the API role: %v", err)
		}
	}
	if _, err := eventbus.Messages(ctx, tx, eventbus.Topic, []string{"x"}); err != nil {
		t.Fatalf("reading the event log as the API role: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind=$1 AND queue='notifications'`, args.Kind()).Scan(&n); err != nil || n != 1 {
		t.Fatalf("inserted jobs = %d (%v), want 1", n, err)
	}
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind='event_replay'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("inserted replay jobs = %d (%v), want 1", n, err)
	}
}

func TestFeedRoleGrants(t *testing.T) {
	t.Run("api", func(t *testing.T) {
		api := roletest.Begin(t, pgtest.Pool(t), apiRoleFile, "pw_api_feeds_")
		if err := api.Keep("UPDATE product_feed_links SET last_fetched_at=now() WHERE false"); err != nil {
			t.Fatal(err)
		}
		api.Refuses("UPDATE product_feed_links SET items=0")
	})
	t.Run("jobs", func(t *testing.T) {
		jobs := roletest.Begin(t, pgtest.Pool(t), "../../../../../db/roles/jobs.sql", "pw_jobs_feeds_")
		if err := jobs.Keep("UPDATE product_feed_links SET items=1 WHERE false"); err != nil {
			t.Fatal(err)
		}
		jobs.Refuses("SELECT sealed_token FROM product_feed_links", "UPDATE product_feed_links SET token_hash=sha256('x')", "DELETE FROM product_feed_links")
	})
}

func TestVerificationRoleGrants(t *testing.T) {
	for _, role := range []string{"api", "jobs", "storefront"} {
		t.Run(role, func(t *testing.T) {
			p := roletest.Begin(t, pgtest.Pool(t), "../../../../../db/roles/"+role+".sql", "pw_verify_"+role+"_")
			if err := p.Keep("SELECT name, content FROM site_verification_tags WHERE false"); err != nil {
				t.Fatal(err)
			}
			if role == "api" {
				if err := p.Keep("DELETE FROM site_verification_tags WHERE false"); err != nil {
					t.Fatal(err)
				}
			} else {
				p.Refuses("INSERT INTO site_verification_tags(name,content) VALUES('msvalidate.01','proof')", "DELETE FROM site_verification_tags")
				if role == "jobs" {
					if err := p.Keep("SELECT id FROM site_verification_tags WHERE false"); err != nil {
						t.Fatal(err)
					}
				} else {
					p.Refuses("SELECT id FROM site_verification_tags")
				}
			}
		})
	}
}

// The payments role reads a native order's identity and version, which its
// refunds and holds are written against, and nothing else of the order: no
// other column, and no write.
func TestPaymentsRoleReadsOnlyGrantedColumns(t *testing.T) {
	owner := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, owner)
	_, order := nativeorder.Place(t, owner, store, "USD", "10.00")
	payments := roletest.Committed(t, owner, "../../../../../db/roles/payments.sql", "merqa_payments_orders_")
	var attach bool
	if err := payments.QueryRow(ctx, `SELECT has_function_privilege(current_user,'commerce.bind_native_checkout()','EXECUTE') OR has_function_privilege(current_user,'commerce.wake_native_fulfillment()','EXECUTE') OR has_function_privilege(current_user,'commerce.announce_native_paid_conversion()','EXECUTE')`).Scan(&attach); err != nil || attach {
		t.Fatalf("trigger-function grant: %v, %v", attach, err)
	}
	var id, version int64
	var owned uuid.UUID
	if err := payments.QueryRow(ctx, `SELECT (SELECT store_id FROM public.store_identity),id,version FROM commerce.orders WHERE id=$1`, order).Scan(&owned, &id, &version); err != nil || owned != store || id != order || version != 1 {
		t.Fatalf("payments role read order %d of %s at version %d: %v", id, owned, version, err)
	}
	rows, err := owner.Query(ctx, `SELECT column_name::text FROM information_schema.columns WHERE table_schema='commerce' AND table_name='orders' ORDER BY ordinal_position`)
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	refused := 0
	for _, column := range columns {
		if column == "id" || column == "version" {
			continue
		}
		refused++
		if _, err := payments.Exec(ctx, `SELECT `+pgx.Identifier{column}.Sanitize()+` FROM commerce.orders WHERE id=$1`, order); !roletest.InsufficientPrivilege(err) {
			t.Errorf("payments role read orders.%s: %v", column, err)
		}
	}
	if len(columns)-refused != 2 || refused < 30 {
		t.Fatalf("orders has columns %v", columns)
	}
	for _, statement := range []string{
		`SELECT * FROM commerce.orders WHERE id=$1`,
		`SELECT count(*) FROM commerce.orders o WHERE o.id=$1 AND o.order_key<>''`,
		`SELECT billing_address->>'email' FROM commerce.orders WHERE id=$1`,
		`SELECT version FROM commerce.orders WHERE id=$1 FOR UPDATE`,
		`UPDATE commerce.orders SET version=version+1 WHERE id=$1`,
		`UPDATE commerce.orders SET funds_state='paid' WHERE id=$1`,
		`DELETE FROM commerce.orders WHERE id=$1`,
		`INSERT INTO commerce.orders(id) VALUES($1+1)`,
	} {
		if _, err := payments.Exec(ctx, statement, order); !roletest.InsufficientPrivilege(err) {
			t.Errorf("payments role ran %q: %v", statement, err)
		}
	}
	var intact bool
	if err := owner.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(version=1 AND funds_state='unpaid') FROM commerce.orders WHERE true`).Scan(&intact); err != nil || !intact {
		t.Fatalf("a refused statement changed the order: %v", err)
	}
}
