package dataretention

import (
	"os"
	"tabcommerce.io/domain/downloads"

	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

const day = 24 * time.Hour

// Reuse event and operation IDs across stores to exercise the composite delete keys.
func seedRows(t *testing.T, db *pgxpool.Pool, store uuid.UUID, eventTime, reviewTime time.Time, count int) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO event_receipts(event_id,body_hash,received_at) SELECT md5(i::text)::uuid, sha256(''::bytea), $1 FROM generate_series(1,$2::int) i`,
		`INSERT INTO event_consumptions(event_id,consumer,consumed_at) SELECT md5(i::text)::uuid, 'apps', $1 FROM generate_series(1,$2::int) i`,
		`INSERT INTO notification_deliveries(event_id,template,state,created_at) SELECT md5(i::text)::uuid, 'test', (ARRAY['accepted','failed','unknown','skipped'])[1+(i-1)%4], $1
		 FROM generate_series(1,$2::int) i`,
	} {
		if _, err := db.Exec(t.Context(), query, eventTime, count); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO review_deliveries(operation_id,state,updated_at) SELECT repeat(md5(i::text),2), (ARRAY['accepted','failed','unknown','acknowledged','suppressed'])[1+(i-1)%5], $1
		FROM generate_series(1,$2::int) i`, reviewTime, count); err != nil {
		t.Fatal(err)
	}
}

func assertRows(t *testing.T, db *pgxpool.Pool, store uuid.UUID, receipts, consumptions, notifications, reviews int) {
	t.Helper()
	for table, want := range map[string]int{"event_receipts": receipts, "event_consumptions": consumptions, "notification_deliveries": notifications, "review_deliveries": reviews} {
		var got int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s rows for %s = %d, want %d", table, store, got, want)
		}
	}
}

func TestRetentionPrunesOnlyExpiredTerminalRows(t *testing.T) {
	db := pgtest.FreshDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	expired := pgtest.Store(t, db)
	boundaryDB, recentDB := pgtest.FreshDB(t), pgtest.FreshDB(t)
	boundary, recent := pgtest.Store(t, boundaryDB), pgtest.Store(t, recentDB)
	seedRows(t, db, expired, now.Add(-91*day), now.Add(-181*day), 5)
	seedRows(t, boundaryDB, boundary, now.Add(-90*day), now.Add(-180*day), 5)
	seedRows(t, recentDB, recent, now.Add(-89*day), now.Add(-179*day), 5)

	for _, query := range []string{
		`INSERT INTO event_consumptions(event_id,consumer,consumed_at) SELECT event_id, 'billing', $1 FROM event_consumptions`,
		`INSERT INTO notification_deliveries(event_id,template,state,created_at) SELECT gen_random_uuid(), 'test', s, $1::timestamptz - interval '1 year' FROM unnest(ARRAY['pending','sending']) s`,
		`INSERT INTO review_deliveries(operation_id,state,updated_at,order_id,customer) VALUES (repeat('f',64), 'retry', $1::timestamptz - interval '1 year', 1, 'buyer')`,
	} {
		if _, err := db.Exec(t.Context(), query, now); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{DB: db, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }, Batch: 2}
	s.Run(t.Context())
	assertRows(t, db, expired, 0, 5, 2, 1)
	s.DB = boundaryDB
	s.Run(t.Context())
	assertRows(t, boundaryDB, boundary, 5, 5, 5, 5)
	s.DB = recentDB
	s.Run(t.Context())
	assertRows(t, recentDB, recent, 5, 5, 5, 5)
}

func TestRetentionBoundsEachTableAndResumes(t *testing.T) {
	db := pgtest.FreshDB(t)
	store := pgtest.Store(t, db)
	now := time.Now()
	old := now.Add(-365 * day)
	const batch = 2
	const count = 200*batch + 1
	seedRows(t, db, store, old, old, count)
	s := &Service{DB: db, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }, Batch: batch}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.Run(ctx)
	assertRows(t, db, store, count, count, count, count)

	s.Run(t.Context())
	assertRows(t, db, store, 1, 1, 1, 1)
	s.Run(t.Context())
	assertRows(t, db, store, 0, 0, 0, 0)
}

func TestRetentionContinuesAfterTableError(t *testing.T) {
	db := pgtest.FreshDB(t)
	store := pgtest.Store(t, db)
	now := time.Now()
	old := now.Add(-365 * day)
	seedRows(t, db, store, old, old, 3)

	// Break only the receipt query in this test's isolated schema.
	if _, err := db.Exec(t.Context(), "ALTER TABLE event_receipts RENAME COLUMN received_at TO missing_received_at"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(t.Context(), "ALTER TABLE event_receipts RENAME COLUMN missing_received_at TO received_at"); err != nil {
			t.Fatal(err)
		}
	}()

	var log bytes.Buffer
	s := &Service{DB: db, Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelError})), Now: func() time.Time { return now }, Batch: 2}
	s.Run(t.Context())
	assertRows(t, db, store, 3, 0, 0, 0)
	if !strings.Contains(log.String(), "table=event_receipts") {
		t.Errorf("missing receipt pruning error in %q", log.String())
	}
}

func TestRetentionSkipsDeliveriesBeingRetried(t *testing.T) {
	db := pgtest.FreshDB(t)
	store := pgtest.Store(t, db)
	now := time.Now()
	old := now.Add(-365 * day)
	seedRows(t, db, store, old, old, 2)

	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	for _, query := range []string{
		`UPDATE notification_deliveries SET state='pending' WHERE event_id=md5('1')::uuid`,
		`UPDATE review_deliveries SET state='retry' WHERE operation_id=repeat(md5('1'),2)`,
	} {
		if _, err := tx.Exec(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}

	// The old terminal versions are still visible to the sweep. It must finish while
	// the retry holds its locks and delete only the other delivery in each table.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := &Service{DB: db, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	s.Run(ctx)
	assertRows(t, db, store, 0, 0, 1, 1)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.Run(t.Context())
	assertRows(t, db, store, 0, 0, 1, 1)
}

// A Merqa Host ticket id is remembered until the ticket could no longer sign in, then deleted
// by this run: the table needs no sweep of its own (host-sso.md).
func TestRetentionDropsSpentHostTicketIDs(t *testing.T) {
	db := pgtest.FreshDB(t)
	pgtest.Store(t, db)
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := db.Exec(t.Context(), `INSERT INTO host_sso_tickets(jti,expires_at)
		SELECT 'expired-ticket-id-' || lpad(i::text, 6, '0'), $1::timestamptz - interval '1 microsecond' FROM generate_series(1,5) i
		UNION ALL SELECT 'boundary-ticket-id-000', $1 UNION ALL SELECT 'current-ticket-id-0000', $1::timestamptz + interval '90 seconds'`, now); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }, Batch: 2}
	s.Run(t.Context())
	rows, err := db.Query(t.Context(), `SELECT jti FROM host_sso_tickets ORDER BY jti`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var kept []string
	for rows.Next() {
		var jti string
		if err := rows.Scan(&jti); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, jti)
	}
	if strings.Join(kept, ",") != "boundary-ticket-id-000,current-ticket-id-0000" {
		t.Fatalf("kept %v", kept)
	}
}

func TestDigitalRetention(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.digital_files(id,name,bytes,digest,created_at)
 SELECT gen_random_uuid(),n,3,encode(sha256('abc'::bytea),'hex'),CASE WHEN n='fresh' THEN now() ELSE now()-interval '30 days' END
 FROM unnest(ARRAY['fresh','unused','listed','sold','bonus']) n;
 INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(1,'Guide','guide','draft','variable');
 INSERT INTO commerce.product_variants(id,product_id) VALUES(2,1);
 INSERT INTO commerce.digital_item_offers(sale_item_id,variant_id) SELECT id,variant_id FROM commerce.sale_items WHERE variant_id=2;
 INSERT INTO commerce.digital_item_files(sale_item_id,position,file_id)
 SELECT s.id,1,f.id FROM commerce.sale_items s CROSS JOIN commerce.digital_files f WHERE s.variant_id=2 AND f.name='bonus';
 INSERT INTO commerce.digital_product_offers(product_id) VALUES(1);
 INSERT INTO commerce.digital_product_files(product_id,position,file_id) SELECT 1,1,id FROM commerce.digital_files WHERE name='listed';
 INSERT INTO commerce.orders(id) VALUES(1);
 INSERT INTO commerce.order_lines(id,order_id) VALUES(1,1);
 INSERT INTO commerce.download_grants(line_id,file_id,used) SELECT 1,id,1 FROM commerce.digital_files WHERE name='sold';
 INSERT INTO commerce.download_events(grant_id,file_id,kind,occurred_at) SELECT id,file_id,'started',now()-interval '2 hours' FROM commerce.download_grants`); err != nil {
		t.Fatal(err)
	}
	var key uuid.UUID
	var digest string
	if err := db.QueryRow(ctx, "SELECT id,digest FROM commerce.digital_files WHERE name='unused'").Scan(&key, &digest); err != nil {
		t.Fatal(err)
	}
	if err := downloads.InstallObject(key, digest, 3, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	s := Service{DB: db, Logger: slog.Default(), Now: time.Now}
	s.Run(ctx)
	if _, err := downloads.OpenObject(key, digest, 3); !os.IsNotExist(err) {
		t.Fatalf("orphan still present: %v", err)
	}
	var names string
	if err := db.QueryRow(ctx, "SELECT string_agg(f.name,',' ORDER BY f.name) FROM commerce.digital_files f").Scan(&names); err != nil || names != "bonus,fresh,listed,sold" {
		t.Fatalf("retained %s %v", names, err)
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT used FROM commerce.download_grants").Scan(&n); err != nil || n != 0 {
		t.Fatalf("stale reservation %d, %v", n, err)
	}
}
