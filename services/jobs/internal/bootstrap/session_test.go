package bootstrap

import (
	"github.com/jackc/pgx/v5/pgtype"
	"testing"
	"time"

	"tabcommerce.io/jobs/internal/modules/auditretention"
	"tabcommerce.io/jobs/internal/modules/dataretention"
	"tabcommerce.io/jobs/internal/modules/feeds"
	"tabcommerce.io/jobs/internal/modules/themegc"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// Open Jobs through its normal configuration path on the test's own migrated database.
func jobsTestContext(t *testing.T, idleTimeout string) *svc.ServiceContext {
	t.Helper()
	pgtest.Store(t, pgtest.Pool(t))
	dsn, err := pgtest.DSNFor(t)
	if err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"APP_ENV": "test", "SEALING_KEY": key.Encode(), "POSTGRES_DSN": dsn,
		"POSTGRES_MAX_CONNS": "", "POSTGRES_STATEMENT_TIMEOUT": "",
		"POSTGRES_LOCK_TIMEOUT": "", "POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT": idleTimeout,
	} {
		t.Setenv(k, v)
	}
	cfg, err := svc.NewConfig()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := svc.NewServiceContext(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sc.Close)
	return sc
}

func TestJobsMaintenanceStatementBudget(t *testing.T) {
	sc := jobsTestContext(t, "")
	ctx, db := t.Context(), sc.DB
	var statement, lock, idle int
	if err := db.QueryRow(ctx, `SELECT
		(SELECT setting::int FROM pg_settings WHERE name='statement_timeout'),
		(SELECT setting::int FROM pg_settings WHERE name='lock_timeout'),
		(SELECT setting::int FROM pg_settings WHERE name='idle_in_transaction_session_timeout')`).Scan(&statement, &lock, &idle); err != nil {
		t.Fatal(err)
	}
	if time.Duration(statement)*time.Millisecond != feeds.SweepTimeout || lock != 10000 || idle != 60000 {
		t.Fatalf("Jobs session settings (ms): statement=%d lock=%d idle-in-tx=%d", statement, lock, idle)
	}
	// The all-store feed selection runs before any per-store work under the 12m sweep.
	if _, err := sqlc.New(db).ListDueFeedConnections(ctx, sqlc.ListDueFeedConnectionsParams{Job: feeds.Job, AsOf: pgtype.Timestamptz{Time: sc.Now(), Valid: true}}); err != nil {
		t.Fatal(err)
	}
	pgtest.Store(t, db)
	// Exercise two whole 1,000-row batches, including the JSON rewrite in audit retention.
	for _, query := range []string{
		`INSERT INTO audit_events(action,resource_type,resource_id,changes,outcome,created_at,minimized) SELECT 'product.update', 'product', i::text, '{"request":{"title":"a"}}', 'succeeded', now() - CASE WHEN i<=1000 THEN interval '400 days' ELSE interval '1 day' END, false FROM generate_series(1,2000) i`,
		`INSERT INTO event_consumptions(event_id,consumer,consumed_at) SELECT gen_random_uuid(), 'billing', now()-interval '100 days' FROM generate_series(1,1000)`,
	} {
		if _, err := db.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	(&auditretention.Service{DB: db, Logger: sc.Logger, Now: sc.Now}).Run(ctx)
	(&dataretention.Service{DB: db, Logger: sc.Logger, Now: sc.Now}).Run(ctx)
	var kept, scrubbed, receipts int
	if err := db.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE minimized),
		(SELECT count(*) FROM event_consumptions) FROM audit_events`).Scan(&kept, &scrubbed, &receipts); err != nil || kept != 1000 || scrubbed != 1000 || receipts != 0 {
		t.Fatalf("audit kept=%d scrubbed=%d old receipts=%d: %v", kept, scrubbed, receipts, err)
	}
	// event_cleanup has a 30s outer limit; exercise its full 1,000-message delete.
	const topic = "session_cleanup"
	if err := eventbus.Initialize(ctx, db, topic); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO watermill_session_cleanup(uuid,payload,transaction_id)
		SELECT gen_random_uuid(), '{}',pg_current_xact_id() FROM generate_series(1,1000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO watermill_offsets_session_cleanup SELECT 'g',"offset",transaction_id FROM watermill_session_cleanup ORDER BY "offset" DESC LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	if n, err := eventbus.Cleanup(ctx, db, topic, []string{"g"}, sc.Now().Add(time.Hour)); err != nil || n != 1000 {
		t.Fatalf("event cleanup removed %d: %v", n, err)
	}
	// Theme GC has its own 20s context and takes its transaction lock before collecting.
	gc := &themegc.Service{DB: db}
	defer gc.Close()
	if err := gc.Run(ctx); err != nil {
		t.Fatal(err)
	}
}
