// Database triggers and indexes of audit R8 (PLT-01, PLT-02, PLT-03, PLT-09, PLT-10, PLT-14),
// proven on a schema of their own: the theme tests change the instance-wide storage phase.
package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

type marks struct{ generation, revision int64 }

func storeMarks(t *testing.T, db *pgxpool.Pool, store uuid.UUID) marks {
	t.Helper()
	var m marks
	if err := db.QueryRow(context.Background(), `SELECT (SELECT generation FROM edge_cache_state WHERE true), (SELECT revision FROM regional_assignments WHERE true)`).Scan(&m.generation, &m.revision); err != nil {
		t.Fatal(err)
	}
	return m
}

func exec(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// PLT-09: the regional revision moves when a column the manifest reads changes, not for scan
// cursors or later verification times.
func TestRegionalRevisionMovesOnlyForManifestColumns(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	exec(t, db, `INSERT INTO regional_assignments(singleton) VALUES (true)`)
	exec(t, db, `INSERT INTO review_settings(admin_key,storefront_key) VALUES(sha256('a'),sha256('s'))`)

	steps := []struct {
		name  string
		sql   string
		moves bool
	}{
		{"review scan cursor", `UPDATE review_settings SET scan_page=scan_page+1 WHERE singleton`, false},
		{"review invitation settings", `UPDATE review_settings SET delay_days=9, version=version+1 WHERE singleton`, false},
		{"review storefront key", `UPDATE review_settings SET storefront_key=sha256('s2') WHERE singleton`, true},
	}
	for _, s := range steps {
		before := storeMarks(t, db, store).revision
		exec(t, db, s.sql)
		after := storeMarks(t, db, store).revision
		if moved := after != before; moved != s.moves {
			t.Errorf("%s: revision %d -> %d, want moved=%t", s.name, before, after, s.moves)
		}
	}
}

// PLT-10: a theme save writes hundreds of file rows; the fence, GC reset and revision seal run
// once per statement, not once per row.
func TestThemeFileTriggersRunPerStatement(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	rows, err := db.Query(context.Background(), `
		SELECT c.relname, t.tgname, (t.tgtype & 1) = 1 AS per_row, p.proname
		FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_proc p ON p.oid = t.tgfoid
		WHERE c.relname IN ('theme_files','theme_revision_files') AND c.relnamespace = current_schema()::regnamespace
		  AND NOT t.tgisinternal`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	statement := map[string]bool{}
	for rows.Next() {
		var table, name, function string
		var perRow bool
		if err := rows.Scan(&table, &name, &perRow, &function); err != nil {
			t.Fatal(err)
		}
		if perRow && (function == "enforce_theme_content_generation" || function == "reset_theme_gc_candidate") {
			t.Errorf("%s.%s still runs %s per row", table, name, function)
		}
		if !perRow && function == "theme_file_rows_written" {
			statement[table+"."+name] = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"theme_files.theme_files_rows_inserted", "theme_files.theme_files_rows_updated", "theme_revision_files.theme_revision_files_rows_inserted"} {
		if !statement[want] {
			t.Errorf("missing statement-level trigger %s (have %v)", want, statement)
		}
	}
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// PLT-10: the statement-level triggers keep every guard of the row-level ones.
func TestStatementTriggersKeepThemeFileGuards(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	var theme uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO themes(name,role) VALUES('R8','unpublished') RETURNING id`).Scan(&theme); err != nil {
		t.Fatal(err)
	}
	insertFiles := `INSERT INTO theme_files(theme_id,path,sha256,size) SELECT $1,p,sha256(p::bytea),1 FROM unnest($2::text[]) p
		ON CONFLICT (theme_id,path) DO UPDATE SET sha256=excluded.sha256,size=excluded.size`

	// GC: every referenced object leaves the candidate list, by insert and by upsert.
	exec(t, db, `INSERT INTO theme_gc_candidates(sha256) SELECT sha256(p::bytea) FROM unnest($1::text[]) p`, []string{"a", "b", "keep"})
	exec(t, db, insertFiles, theme, []string{"a", "b"})
	var left int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_gc_candidates WHERE sha256 IN (sha256('a'),sha256('b'),sha256('keep'))`).Scan(&left); err != nil || left != 1 {
		t.Fatalf("gc candidates left = %d (%v), want only the unreferenced one", left, err)
	}

	// Fence: in the primary phase every row needs a verified object, or the statement fails whole.
	exec(t, db, `UPDATE theme_storage_control SET phase='primary'`)
	exec(t, db, `INSERT INTO theme_content_objects(kind,sha256,size,protected_until,verified) VALUES('objects',sha256('c'),1,now(),true)`)
	if _, err := db.Exec(ctx, insertFiles, theme, []string{"c", "d"}); sqlState(err) != "55000" {
		t.Fatalf("insert with an unverified object: %v, want 55000", err)
	}
	var written int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM theme_files WHERE theme_id=$1 AND path IN ('c','d')`, theme).Scan(&written); err != nil || written != 0 {
		t.Fatalf("refused statement wrote %d rows (%v)", written, err)
	}
	if _, err := db.Exec(ctx, `UPDATE theme_files SET sha256=sha256('d') WHERE theme_id=$1 AND path='a'`, theme); sqlState(err) != "55000" {
		t.Fatalf("update to an unverified object: %v, want 55000", err)
	}
	exec(t, db, insertFiles, theme, []string{"c"})
	exec(t, db, `UPDATE theme_storage_control SET phase='frozen_primary'`)
	if _, err := db.Exec(ctx, insertFiles, theme, []string{"c"}); sqlState(err) != "55000" {
		t.Fatalf("write while frozen: %v, want 55000", err)
	}
	exec(t, db, `UPDATE theme_storage_control SET phase='legacy'`)

	// Seal: files join a revision only in the transaction that created it.
	var sealed uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO theme_revisions(theme_id,theme_version,source,digest) VALUES($1,1,'save',sha256('r1')) RETURNING id`, theme).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO theme_revision_files(revision_id,path,sha256,size) VALUES($1,'a',sha256('a'),1)`, sealed); sqlState(err) != "23514" {
		t.Fatalf("file added to a sealed revision: %v, want 23514", err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fresh uuid.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO theme_revisions(theme_id,theme_version,source,digest) VALUES($1,2,'save',sha256('r2')) RETURNING id`, theme).Scan(&fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO theme_revision_files(revision_id,path,sha256,size) SELECT $1,p,sha256(p::bytea),1 FROM unnest($2::text[]) p`, fresh, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM theme_revision_files WHERE revision_id=$1 AND path='a'`, fresh); sqlState(err) != "23514" {
		t.Fatalf("deleting one file of a revision: %v, want 23514", err)
	}
	exec(t, db, `DELETE FROM theme_revisions WHERE id=$1`, fresh)
}

// PLT-02, PLT-03, PLT-14: the indexes the list and cleanup queries need exist and are valid,
// and the ones they replace are gone.
func TestListAndCleanupIndexesAreValid(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	want := map[string]bool{
		"audit_events_store_id_idx": true, "audit_events_resource_id_idx": true, "audit_events_created_idx": true,
		"audit_events_unminimized_idx": true, "ops_audit_events_store_id_idx": true, "notification_deliveries_attention_idx": true,
		"notification_deliveries_created_idx": true, "event_receipts_received_idx": true, "event_consumptions_consumed_idx": true,
		"sessions_expires_idx":       true,
		"audit_events_store_created": false, "audit_events_resource": false, "ops_audit_events_store": false,
	}
	for name, present := range want {
		var valid *bool
		err := db.QueryRow(context.Background(), `SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
			WHERE c.relname=$1 AND c.relnamespace=current_schema()::regnamespace`, name).Scan(&valid)
		switch {
		case present && err != nil:
			t.Errorf("index %s: %v", name, err)
		case present && (valid == nil || !*valid):
			t.Errorf("index %s is not valid", name)
		case !present && err == nil:
			t.Errorf("index %s should have been dropped", name)
		}
	}
}
