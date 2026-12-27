// The Jobs worker's least-privilege database role (db/roles/jobs.sql, audit R8 PLT-11) is checked
// against every query Jobs runs, the triggers its writes fire, River, the platform event log and
// the tables and columns it must never reach.
package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"tabcommerce.io/domain/platformevents"
	"tabcommerce.io/jobs/internal/modules/eventquarantine"
	"tabcommerce.io/jobs/internal/modules/notifications"
	"tabcommerce.io/jobs/internal/modules/schedule"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

const jobsRoleFile = "../../../../../db/roles/jobs.sql"

// jobsQueryFiles are the generated query files Jobs runs as its role.
var jobsQueryFiles = []string{"sqlc/*.sql.go", "../../../../../packages/go/domain/customdata/internal/registrydb/usage.sql.go", "../../../../../packages/go/domain/platformevents/internal/eventdb/webhooks.sql.go",
	"../../../../../packages/go/domain/support/internal/supportdb/cleanup.sql.go",
	"../../../../../packages/go/domain/supportwake/internal/wakedb/wake.sql.go",
	"../../../../../packages/go/domain/supportwake/internal/wakedb/dispatch.sql.go",
}

// jobsRefusedTables are the tables the Jobs role gets no privilege on, each with its owner.
var jobsRefusedTables = map[string]string{
	"consent_minute_budget":   "Storefront-only per-store interaction allowance",
	"meta_funnel_intake":      "Storefront intake view",
	"tracking_import_reports": "API migration run receipts",

	"feed_id_reports":     "API migration run receipts",
	"account_codes":       "API accounts",
	"host_sso_keys":       "API accounts",
	"account_mail_limits": "API accounts",
	"sessions":            "API accounts",
	"ops_staff":           "API Ops console",
	"team_members":        "API team (EE)",
	"team_invitations":    "API team (EE)",
	"team_roles":          "API team (EE)",

	"developer_refresh_history":    "API theme CLI OAuth",
	"store_gateways":               "API payments",
	"store_scan_findings":          "API compatibility scan comparison",
	"store_blocked_product_counts": "API scanner and Ops blocked product demand",
	"migrator_runs":                "API owns import sessions",
	"active_app_extensions":        "Only API and Storefront resolve installed extension files",
	"external_app_online_access":   "API owns session-bound app credentials",
	"external_app_codes":           "API owns unredeemed grants",
	"external_app_directory":       "Only the API accepts signed directory sequences",
	"integration_limits":           "API public API quotas",
	"integration_requests":         "API public API receipts",
	"starter_releases":             "API theme installs",
	"theme_write_limits":           "API theme object charges and upload admission",
	"theme_catalog_entries":        "API theme catalogue",
	"storefront_challenge_nonces":  "Storefront",

	"river_migration":    "db-migrator",
	"river_notification": "River (unused with pgx)",
}

func jobsQueries(t *testing.T) []roletest.Query { return roletest.Queries(t, jobsQueryFiles...) }

func TestJobsPublishesOnlyOriginalCompletedLedgerFact(t *testing.T) {
	p := roletest.Begin(t, pgtest.Pool(t), jobsRoleFile, "merqa_jobs_fact_")
	store, id := uuid.New(), uuid.New()
	p.Owner(`INSERT INTO store_identity(store_id) VALUES($1)`, store)
	p.Owner(`INSERT INTO stores(name) VALUES('ledger event')`)
	p.Owner(`INSERT INTO commerce.payment_outbox(event_id,topic,business_key,body) VALUES ($2, 'order.paid', 'original', convert_to(jsonb_build_object('store_id',$1::uuid,'id',$2::uuid,'origin','platform','version',1,'time',now(),'type','order.paid','resource',jsonb_build_object('kind','order','id','47'))::text,'UTF8'))`, store, id)
	const record = `INSERT INTO commerce.payment_outbox_receipts(event_id,consumer,digest) SELECT event_id, 'payment_outbox', digest FROM commerce.payment_outbox WHERE event_id=$1`
	if err := p.Keep(record, id); err == nil {
		t.Fatal("published a ready fact")
	}
	if err := p.Keep(`UPDATE commerce.payment_outbox SET state='done' WHERE event_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if err := p.Keep(`INSERT INTO commerce.payment_outbox_receipts(event_id,consumer,digest) VALUES ($1, 'payment_outbox', repeat('0',64))`, id); err == nil {
		t.Fatal("published a different digest")
	}
	if err := p.Keep(record, id); err != nil {
		t.Fatal(err)
	}
	if err := p.Keep(record, id); err == nil {
		t.Fatal("published twice")
	}
	var count int
	if err := p.QueryRow(`SELECT count(*) FROM watermill_platform_events WHERE uuid=$1 AND payload->>'type'='order.paid' AND payload->>'store_id'=$2 AND payload->'resource'->>'id'='47'`, id.String(), store.String()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("original publications=%d, err=%v", count, err)
	}
	p.Refuses(`UPDATE commerce.payment_outbox SET body='forged'`, `UPDATE commerce.payment_outbox SET recheck_resolved=true`, `UPDATE commerce.payment_outbox_receipts SET digest=repeat('0',64)`, `DELETE FROM commerce.payment_outbox_receipts`)
}

func TestJobsRoleGrantsEveryQueriedTable(t *testing.T) {
	roletest.GrantsEveryQueriedTable(t, jobsRoleFile, jobsQueries(t), map[string][]string{
		"river_job": {"River"}, "river_leader": {"River"}, "river_queue": {"River"},
		"watermill_" + eventbus.Topic: {"eventbus.Subscriber", "eventbus.Cleanup", "eventbus.Messages", "eventbus.LaterAboutSameResource"}, "watermill_offsets_" + eventbus.Topic: {"eventbus.Subscriber"},
	})
}

// Every Jobs query runs as the role (EXPLAIN checks privileges like execution does); the writes'
// triggers and sequences are covered; every table is granted or refused on purpose; and the role
// can neither change the schema nor read credentials it never uses.
func TestJobsRoleRunsEveryQueryAndNothingElse(t *testing.T) {
	queries := jobsQueries(t)
	p := roletest.Begin(t, pgtest.Pool(t), jobsRoleFile, "pw_jobs_test_")
	p.RunsEveryQuery(queries)
	p.CoversTriggers()
	p.CoversSequences(queries)
	p.ClassifiesEveryTable(jobsRefusedTables)
	if err := p.Run("SELECT version, dirty FROM schema_migrations"); err != nil {
		t.Fatal(err)
	}
	p.Refuses("UPDATE schema_migrations SET dirty=false", "DELETE FROM schema_migrations", "INSERT INTO schema_migrations(version,dirty) VALUES(99,false)")

	p.Refuses(
		`INSERT INTO commerce.stock_holds(id,created_at) VALUES(gen_random_uuid(),now())`,
		`UPDATE commerce.stock_holds SET expires_at=NULL`,
		`UPDATE consent_daily SET shown=0`, `DELETE FROM consent_daily`, `INSERT INTO consent_daily DEFAULT VALUES`,
		`SELECT objects_used FROM theme_write_limits`, `UPDATE theme_write_limits SET active=false`,
		`SELECT token FROM custom_domains`, `UPDATE custom_domains SET token='new'`,
		`UPDATE custom_domains SET created_at=now()`, `DELETE FROM custom_domains`,
		`UPDATE feed_id_rules SET prefix='changed'`, `SELECT report FROM feed_id_reports`,
		`UPDATE meta_conversion_settings SET sealed_token=decode('00','hex')`,
		// No DDL, no ownership, no role changes.
		`CREATE TABLE pw_jobs_probe(x int)`, `CREATE TABLE public.pw_jobs_probe(x int)`, `CREATE SCHEMA pw_jobs_probe`,
		`CREATE FUNCTION pw_jobs_probe() RETURNS int LANGUAGE sql AS 'SELECT 1'`, `CREATE INDEX ON stores(name)`,
		`ALTER TABLE stores ADD COLUMN pw_jobs_probe int`, `ALTER TABLE river_job DISABLE TRIGGER ALL`, `DROP TABLE themes`, `DROP INDEX river_job_kind`,
		`TRUNCATE audit_events`, `TRUNCATE river_job`, `TRUNCATE watermill_platform_events`, `CREATE ROLE pw_jobs_probe`,
		// Accounts, Ops and credentials Jobs never uses.
		`SELECT 1 FROM sessions`, `SELECT 1 FROM ops_staff`, `SELECT 1 FROM team_members`, `SELECT state_hash FROM store_payment_connections`,
		`SELECT body_hash FROM event_receipts`,
		`SELECT password_hash FROM users`, `SELECT failed_sign_ins FROM users`, `SELECT * FROM users`,
		`SELECT token_hash FROM integration_tokens`,
		`SELECT token_hash FROM external_app_online_access`, `SELECT refresh_hash FROM external_apps`, `SELECT code_hash FROM external_app_codes`, `UPDATE external_apps SET state='installed'`,
		`SELECT sequence FROM external_app_directory`, `UPDATE external_app_directory SET sequence=1`,
		`UPDATE application_installations SET topics=ARRAY['order.paid']`, `UPDATE application_installations SET token_id=NULL`,
		`SELECT access_hash FROM developer_grants`, `SELECT refresh_hash FROM developer_grants`, `SELECT user_code_hash FROM developer_attempts`,

		// Writes that are the API's.
		`INSERT INTO users(email,name,password_hash) VALUES ('x@example.test','x','x')`, `UPDATE users SET name='x'`,
		`INSERT INTO memberships(user_id,role) VALUES (gen_random_uuid(), 'owner')`, `DELETE FROM memberships`,
		`UPDATE integration_tokens SET scopes='{}'`, `INSERT INTO stores(name) VALUES ('x')`, `DELETE FROM stores`,
		`UPDATE notification_template_texts SET subject='x'`, `DELETE FROM notification_template_texts`,
		`DELETE FROM themes`, `UPDATE ops_settings SET value='{}'`, `UPDATE notification_settings SET sealed_config='\x'`,
		`UPDATE stores SET suspended_at=NULL`, `UPDATE stores SET name='x'`, `UPDATE stores SET password='x'`, `UPDATE themes SET version=version+1`,
		`UPDATE review_settings SET storefront_key='\x'`,
		// Archive reads are online; restore writes are offline. Only the subject
		// erasure command may remove customer documents and patch receipts.
		`INSERT INTO commerce.native_field_definitions DEFAULT VALUES`, `UPDATE commerce.native_field_definitions SET public_read=false`,
		`INSERT INTO commerce.native_metafield_documents DEFAULT VALUES`, `DELETE FROM commerce.native_metafield_documents`,
		`INSERT INTO commerce.custom_data_commands DEFAULT VALUES`, `DELETE FROM commerce.custom_data_commands`,
		// The event log: Jobs consumes and prunes; only the Storefront publishes.
		`INSERT INTO watermill_platform_events(uuid,payload,metadata,transaction_id) VALUES ('x','{}','{}',pg_current_xact_id())`,
	)
}

// EXPLAIN does not fire triggers or run functions: these writes do, as the role, through the paths
// Jobs takes (billing pause, key rotation promotion, a scheduled theme publication, the review scan
// cursor, regional activation and publication, a legacy theme body, the theme storage restore flag,
// advisory locks).
func TestJobsRoleWritesFireTheirTriggers(t *testing.T) {
	p := roletest.Begin(t, pgtest.Pool(t), jobsRoleFile, "pw_jobs_test_")
	store, node, live, next := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	host := "jobs-" + uuid.NewString()[:8] + ".example.test"
	p.Owner(`INSERT INTO store_identity(store_id) VALUES($1)`, store)
	p.Owner(`INSERT INTO stores(name) VALUES('role')`)
	p.Owner(`INSERT INTO regional_nodes(id,name,region,origin,token_hash) VALUES($1,'role','iad','https://node.example.test',sha256('t'))`, node)
	p.Owner(`INSERT INTO regional_assignments(desired_node_id) VALUES ($1)`, node)
	p.Owner(`INSERT INTO domains(host,kind) VALUES ($1, 'platform')`, host)

	p.Owner(`INSERT INTO review_settings(admin_key,storefront_key) VALUES (sha256('a'), sha256('s'))`)
	// The theme to publish is stored ahead of the live one: themes_one_main_per_store is checked row by
	// row, so a publication that promotes before it demotes fails whenever it reaches that row first.
	p.Owner(`INSERT INTO themes(id,name,role) VALUES ($2, 'next', 'unpublished'), ($1, 'live', 'main')`, live, next)
	for _, step := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE stores SET billing_paused=true `, nil},

		// UnpublishScheduledMain, then PublishScheduledTheme: the order Jobs runs them in.
		{`UPDATE themes SET role='unpublished',updated_at=now() WHERE role='main' AND id<>$1`, []any{next}},
		{`UPDATE themes SET role='main',updated_at=now() WHERE id=$1`, []any{next}},
		{`UPDATE review_settings SET scan_page=scan_page+1`, nil},
		{`UPDATE regional_assignments SET active_node_id=desired_node_id`, nil},
		{`INSERT INTO theme_blobs(sha256,body) VALUES(sha256($1::bytea),$1::bytea) ON CONFLICT DO NOTHING`, []any{[]byte("role " + host)}},
		{`UPDATE stores SET billing_paused=false `, nil},
		// Functions EXPLAIN does not run: the theme storage restore flag, advisory locks.
		{`SELECT set_config('merqa.legacy_theme_restore','on',true)`, nil},
		{`SELECT pg_try_advisory_xact_lock(1464819720)`, nil},
	} {
		if err := p.Keep(step.sql, step.args...); err != nil {
			t.Fatalf("%s as the Jobs role: %v", step.sql, err)
		}
	}
}

// errorLog records the error records River and Watermill log: a missing privilege inside their
// maintenance loops is logged, not returned.
type errorLog struct {
	mu      sync.Mutex
	records []string
}

func (l *errorLog) Enabled(_ context.Context, level slog.Level) bool { return level >= slog.LevelError }
func (l *errorLog) Handle(_ context.Context, r slog.Record) error {
	text := r.Message
	r.Attrs(func(a slog.Attr) bool { text += " " + a.String(); return true })
	l.mu.Lock()
	l.records = append(l.records, text)
	l.mu.Unlock()
	return nil
}
func (l *errorLog) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *errorLog) WithGroup(string) slog.Handler      { return l }
func (l *errorLog) errors() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.records...)
}

type roleProbeArgs struct {
	Token string `json:"token"`
}

func (roleProbeArgs) Kind() string { return "role_probe" }

type roleProbeWorker struct {
	river.WorkerDefaults[roleProbeArgs]
	attempts chan int
}

func (w *roleProbeWorker) Work(_ context.Context, j *river.Job[roleProbeArgs]) error {
	w.attempts <- j.Attempt
	if j.Attempt == 1 {
		return errors.New("first attempt fails, so River records it and retries")
	}
	return nil
}

// The Jobs River client runs as the role with the production configuration: it is elected leader,
// enqueues and works a periodic sweep, works a job that fails once and is retried, completes it,
// and stops; River's daily reindex runs as the role. Nothing is logged at error level.
func TestJobsRoleRunsTheRiverClient(t *testing.T) {
	owner := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx := context.Background()
	if err := riverqueue.Migrate(ctx, owner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, owner, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	db := roletest.Committed(t, owner, jobsRoleFile, "pw_jobs_test_")
	log := &errorLog{}
	swept := make(chan struct{}, 1)
	probe := &roleProbeWorker{attempts: make(chan int, 4)}
	workers := river.NewWorkers()
	river.AddWorker(workers, probe)
	client, err := schedule.New(db, slog.New(log)).Client([]schedule.Job{{Name: "role_probe_sweep", Every: time.Minute, Timeout: time.Minute, Run: func(context.Context) {
		select {
		case swept <- struct{}{}:
		default:
		}
	}}}, workers)
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := client.Start(runCtx); err != nil {
		t.Fatalf("River client start as the Jobs role: %v", err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.InsertTx(ctx, tx, roleProbeArgs{Token: uuid.NewString()}, &river.InsertOpts{Queue: "notifications", MaxAttempts: 3}); err != nil {
		t.Fatalf("River insert as the Jobs role: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-swept: // the periodic enqueuer runs on the leader only: election worked
	case <-runCtx.Done():
		t.Fatalf("periodic sweep never ran as the Jobs role; errors: %v", log.errors())
	}
	for want := 1; want <= 2; want++ {
		select {
		case got := <-probe.attempts:
			if got != want {
				t.Fatalf("attempt %d, want %d", got, want)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("job attempt %d never ran as the Jobs role; errors: %v", want, log.errors())
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var completed int
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind='role_probe' AND state='completed'`).Scan(&completed); err != nil {
			t.Fatal(err)
		}
		if completed == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never completed as the Jobs role; errors: %v", log.errors())
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop, stopCancel := context.WithTimeout(ctx, 10*time.Second)
	defer stopCancel()
	if err := client.Stop(stop); err != nil {
		t.Fatalf("River stop as the Jobs role: %v", err)
	}
	// River's leader runs REINDEX INDEX CONCURRENTLY on these daily (MAINTAIN on river_job).
	for _, index := range river.ReindexerIndexNamesDefault() {
		if _, err := db.Exec(ctx, `REINDEX INDEX CONCURRENTLY `+index); err != nil {
			t.Errorf("River's reindex of %s as the Jobs role: %v", index, err)
		}
	}
	if errs := log.errors(); len(errs) > 0 {
		t.Fatalf("River logged errors as the Jobs role: %v", errs)
	}
}

// A consumer group runs as the role: it subscribes (registering its cursor), consumes and
// acknowledges an event, quarantines one it can never read, and the retention cleanup prunes the
// events behind every cursor. The Storefront publishes them (as the owner here).
func TestJobsRoleConsumesPlatformEvents(t *testing.T) {
	owner := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx := context.Background()
	if err := riverqueue.Migrate(ctx, owner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, owner, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	db := roletest.Committed(t, owner, jobsRoleFile, "pw_jobs_test_")
	publish := func(body string) {
		t.Helper()
		tx, err := owner.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := eventbus.PublishTx(ctx, tx, eventbus.Topic, uuid.NewString(), []byte(body), slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	publish(`{"store_id":"` + uuid.NewString() + `","unreadable":true}`)
	publish(`{"store_id":"` + uuid.NewString() + `"}`)
	log := &errorLog{}
	consumed := make(chan []byte, 2)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	consumer := &eventquarantine.Consumer{DB: db, Group: "role_probe", Logger: slog.New(log), Consume: func(_ context.Context, payload []byte) error {
		consumed <- payload
		if bytes.Contains(payload, []byte("unreadable")) {
			return eventquarantine.Malformed(errors.New("probe"))
		}
		return nil
	}}
	done := make(chan error, 1)
	go func() { done <- consumer.Run(runCtx) }()
	// An event is visible once no older transaction is open anywhere in the cluster, and the tests of
	// other packages share it: a role test may keep one open for as long as it waits for a lock.
	for i := 0; i < 2; i++ {
		select {
		case <-consumed:
		case <-time.After(100 * time.Second):
			t.Fatalf("event %d never consumed as the Jobs role; errors: %v", i+1, log.errors())
		}
	}
	// Both are acknowledged once the cursor passes them; wait for it, then stop the consumer.
	deadline := time.Now().Add(100 * time.Second)
	for {
		var behind bool
		if err := owner.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM watermill_platform_events m WHERE NOT EXISTS(
			SELECT 1 FROM watermill_offsets_platform_events o WHERE o.consumer_group='role_probe'
			AND (o.last_processed_transaction_id, o.offset_acked) >= (m.transaction_id, m."offset")))`).Scan(&behind); err != nil {
			t.Fatal(err)
		}
		if !behind {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("events never acknowledged as the Jobs role; errors: %v", log.errors())
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Errors logged while it worked; stopping cancels its poll, which Watermill logs as an error too.
	beforeStop := log.errors()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("consumer as the Jobs role: %v", err)
	}
	var quarantined int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM event_quarantine WHERE consumer='role_probe'`).Scan(&quarantined); err != nil || quarantined != 1 {
		t.Fatalf("quarantined = %d (%v), want 1", quarantined, err)
	}
	// An operator's replay of it runs as the role too: the log read, the notifications order guard, the
	// handler and the row's removal.
	var event string
	if err := owner.QueryRow(ctx, `SELECT event_id FROM event_quarantine WHERE consumer='role_probe'`).Scan(&event); err != nil {
		t.Fatal(err)
	}
	consumer.Consume = func(context.Context, []byte) error { return nil }
	consumer.Superseded = func(ctx context.Context, event string) (bool, error) {
		return notifications.Superseded(ctx, db, eventbus.Topic, event)
	}
	replayer := &eventquarantine.Replayer{DB: db, Consumers: []*eventquarantine.Consumer{consumer}, Logger: slog.New(log)}
	if err := replayer.Work(ctx, &river.Job[platformevents.ReplayArgs]{JobRow: &rivertype.JobRow{}, Args: platformevents.ReplayArgs{Consumer: "role_probe", EventID: event}}); err != nil {
		t.Fatalf("replay as the Jobs role: %v", err)
	}
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM event_quarantine WHERE consumer='role_probe'`).Scan(&quarantined); err != nil || quarantined != 0 {
		t.Fatalf("after the replay %d rows (%v), want 0", quarantined, err)
	}
	if n, err := eventbus.Cleanup(ctx, db, eventbus.Topic, []string{"role_probe"}, time.Now().Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("cleanup as the Jobs role pruned %d (%v), want 2", n, err)
	}
	for _, e := range beforeStop {
		if !isQuarantineLog(e) {
			t.Errorf("consumer logged an error as the Jobs role: %s", e)
		}
	}
}

func isQuarantineLog(text string) bool { return strings.HasPrefix(text, "event quarantined ") }
