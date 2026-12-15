package pgroles_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgroles"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

func TestParse(t *testing.T) {
	got, err := pgroles.Parse(" storefront=pw_storefront, api=pw_api ,jobs=pw_jobs")
	if err != nil {
		t.Fatal(err)
	}
	want := []pgroles.Grant{{File: "storefront", Role: "pw_storefront"}, {File: "api", Role: "pw_api"}, {File: "jobs", Role: "pw_jobs"}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if got, err := pgroles.Parse(""); err != nil || len(got) != 0 {
		t.Fatalf("empty spec: %v, %v", got, err)
	}
	// A file name is a bare name inside the roles directory, never a path; a pair names both sides once.
	for _, bad := range []string{"api", "api=", "=pw_api", "../api=pw_api", "a/b=pw_api", "api=pw_api,api=other", "api=pw_api=x"} {
		if _, err := pgroles.Parse(bad); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
}

// testRole creates a role that lives for the test. Roles are cluster-wide, so the name is unique.
func testRole(t *testing.T, db *pgxpool.Pool, attributes string) string {
	t.Helper()
	var role string
	if err := db.QueryRow(context.Background(), `SELECT 'merqa_migrator_test_' || replace(gen_random_uuid()::text, '-', '')`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	quoted := pgx.Identifier{role}.Sanitize()
	if _, err := db.Exec(context.Background(), "CREATE ROLE "+quoted+" "+attributes); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), "DROP OWNED BY "+quoted)
		_, _ = db.Exec(context.Background(), "DROP ROLE "+quoted)
	})
	return role
}

func may(t *testing.T, db *pgxpool.Pool, check string, args ...any) bool {
	t.Helper()
	var ok bool
	if err := db.QueryRow(context.Background(), "SELECT "+check, args...).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestApplyMakesTheFileTheWholeTruth(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	role := testRole(t, db, "NOLOGIN")
	quoted := pgx.Identifier{role}.Sanitize()
	dir := t.TempDir()
	file := "GRANT USAGE ON SCHEMA :\"schema\" TO :\"role\";\n-- a comment; with a semicolon\n" +
		"GRANT SELECT ON :\"schema\".stores TO :\"role\";\nGRANT SELECT(id, email) ON :\"schema\".users TO :\"role\";\n"
	if err := os.WriteFile(filepath.Join(dir, "demo.sql"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	// Grants an earlier version of the file made, or someone made by hand: a table, a column, a sequence.
	if _, err := db.Exec(ctx, "GRANT SELECT, DELETE ON sessions TO "+quoted+"; GRANT UPDATE(name) ON stores TO "+quoted+
		"; GRANT SELECT(password_hash) ON users TO "+quoted+"; GRANT USAGE ON SEQUENCE membership_revision TO "+quoted); err != nil {
		t.Fatal(err)
	}

	for range 2 { // applying twice is the same as applying once
		if err := pgroles.Apply(ctx, db, dir, []pgroles.Grant{{File: "demo", Role: role}}); err != nil {
			t.Fatal(err)
		}
	}
	for check, want := range map[string]bool{
		"has_table_privilege($1, 'stores', 'SELECT')":                  true,
		"has_column_privilege($1, 'users', 'email', 'SELECT')":         true,
		"has_column_privilege($1, 'users', 'password_hash', 'SELECT')": false,
		"has_table_privilege($1, 'sessions', 'SELECT')":                false,
		"has_table_privilege($1, 'sessions', 'DELETE')":                false,
		"has_column_privilege($1, 'stores', 'name', 'UPDATE')":         false,
		"has_sequence_privilege($1, 'membership_revision', 'USAGE')":   false,
	} {
		if got := may(t, db, check, role); got != want {
			t.Errorf("%s = %t, want %t", check, got, want)
		}
	}
}

func TestCommerceRoleRevocationAndMirrorRefusal(t *testing.T) {
	db := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx := context.Background()
	var slot string
	if err := db.QueryRow(ctx, `SELECT current_schema()`).Scan(&slot); err != nil {
		t.Fatal(err)
	}
	commerce := pgx.Identifier{pgroles.CommerceSchema(slot)}.Sanitize()
	pgtest.Store(t, db)
	role := testRole(t, db, "NOLOGIN")
	quoted := pgx.Identifier{role}.Sanitize()
	// Deliberately overgrant and then reapply the actual Storefront role file.
	if _, err := db.Exec(ctx, `GRANT SELECT ON `+commerce+`.review_moderation_receipts TO `+quoted); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if err := pgroles.Apply(ctx, db, "../../../../db/roles", []pgroles.Grant{{File: "storefront", Role: role}}); err != nil {
		t.Fatal(err)
	}
	if may(t, db, `has_table_privilege($1, $2, 'SELECT')`, role, commerce+".review_moderation_receipts") {
		t.Fatal("raw row overgrant survived reapply")
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+quoted); err != nil {
		t.Fatal(err)
	}
	// The reapplied file is in force: the role reads the store's own catalog and no mirror relation.
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+commerce+`.products`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("native catalog: count=%d, err=%v", count, err)
	}
	for _, relation := range []string{"review_moderation_receipts"} {
		if _, err := tx.Exec(ctx, `SAVEPOINT refused`); err != nil {
			t.Fatal(err)
		}
		var pg *pgconn.PgError
		if _, err := tx.Exec(ctx, `SELECT 1 FROM `+commerce+`.`+relation+``); !errors.As(err, &pg) || pg.Code != "42501" {
			t.Fatalf("%s: %v, want permission denied", relation, err)
		}
		if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT refused`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestApplyRefusesWhatIsNotALeastPrivilegeRole(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo.sql"), []byte("GRANT SELECT ON :\"schema\".stores TO :\"role\";\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plain := testRole(t, db, "NOLOGIN")

	err := pgroles.Apply(ctx, db, dir, []pgroles.Grant{{File: "demo", Role: "merqa_migrator_test_missing"}})
	if err == nil || !strings.Contains(err.Error(), `role "merqa_migrator_test_missing" does not exist`) {
		t.Errorf("missing role: %v", err)
	}
	err = pgroles.Apply(ctx, db, dir, []pgroles.Grant{{File: "absent", Role: plain}})
	if err == nil || !strings.Contains(err.Error(), "absent.sql") {
		t.Errorf("missing file: %v", err)
	}

	elevated := testRole(t, db, "NOLOGIN CREATEDB")
	member := testRole(t, db, "NOLOGIN")
	if _, err := db.Exec(ctx, "GRANT "+pgx.Identifier{plain}.Sanitize()+" TO "+pgx.Identifier{member}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	owner := testRole(t, db, "NOLOGIN")
	var schema string
	if err := db.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "CREATE TABLE migrator_role_owned(i int); ALTER TABLE migrator_role_owned OWNER TO "+pgx.Identifier{owner}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	for role, reason := range map[string]string{elevated: "elevated attribute", member: "member of another role", owner: "owns"} {
		err := pgroles.Apply(ctx, db, dir, []pgroles.Grant{{File: "demo", Role: role}})
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("want refusal for %q, got %v", reason, err)
		}
		if may(t, db, "has_table_privilege($1, 'stores', 'SELECT')", role) && role != owner {
			t.Errorf("%s: granted despite the refusal", reason)
		}
	}
}

// The files of db/roles apply through the migrator to what `up` builds: the migrations, the
// event log and River's tables.
func TestApplyAppliesTheRepositoryFiles(t *testing.T) {
	db := roletest.SchemaOnly(t, pgtest.IsolatedPool(t)) // River's migrator must not find public's tables
	if err := eventbus.Initialize(context.Background(), db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if err := riverqueue.Migrate(context.Background(), db, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.Abs("../../../../db/roles")
	if err != nil {
		t.Fatal(err)
	}
	grants := []pgroles.Grant{{File: "storefront", Role: testRole(t, db, "NOLOGIN")}, {File: "api", Role: testRole(t, db, "NOLOGIN")}, {File: "jobs", Role: testRole(t, db, "NOLOGIN")}}
	if err := pgroles.Apply(context.Background(), db, dir, grants); err != nil {
		t.Fatal(err)
	}
	if !may(t, db, "has_table_privilege($1, 'domains', 'SELECT')", grants[0].Role) || may(t, db, "has_table_privilege($1, 'sessions', 'SELECT')", grants[0].Role) {
		t.Error("storefront grants are not the file's")
	}
	if !may(t, db, "has_table_privilege($1, 'sessions', 'INSERT')", grants[1].Role) || may(t, db, "has_table_privilege($1, 'event_receipts', 'SELECT')", grants[1].Role) {
		t.Error("api grants are not the file's")
	}
	if !may(t, db, "has_table_privilege($1, 'river_leader', 'UPDATE')", grants[2].Role) || may(t, db, "has_table_privilege($1, 'river_leader', 'UPDATE')", grants[1].Role) {
		t.Error("River grants are not the files'")
	}
	if !may(t, db, "has_column_privilege($1, 'users', 'email', 'SELECT')", grants[2].Role) || may(t, db, "has_column_privilege($1, 'users', 'password_hash', 'SELECT')", grants[2].Role) {
		t.Error("jobs grants are not the file's")
	}
}

// A REINDEX INDEX CONCURRENTLY that was interrupted leaves an invalid index named <index>_ccnew.
// Only the owner can drop it; River, running as the Jobs role, cannot.
func TestDropInterruptedReindexes(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	if _, err := db.Exec(ctx, "CREATE TABLE migrator_reindex(i int); INSERT INTO migrator_reindex VALUES (1), (1); CREATE INDEX migrator_reindex_i ON migrator_reindex(i)"); err != nil {
		t.Fatal(err)
	}
	// A unique index cannot be built over duplicates: the failed concurrent build stays, invalid.
	if _, err := db.Exec(ctx, "CREATE UNIQUE INDEX CONCURRENTLY migrator_reindex_i_ccnew ON migrator_reindex(i)"); err == nil {
		t.Fatal("the fixture index was built")
	}
	// Same suffix, but valid: not a leftover, must stay.
	if _, err := db.Exec(ctx, "CREATE INDEX migrator_reindex_keep_ccnew ON migrator_reindex(i)"); err != nil {
		t.Fatal(err)
	}
	dropped, err := pgroles.DropInterruptedReindexes(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 1 || dropped[0] != "migrator_reindex_i_ccnew" {
		t.Fatalf("dropped %v", dropped)
	}
	var left []string
	rows, err := db.Query(ctx, `SELECT indexname::text FROM pg_indexes WHERE schemaname = current_schema() AND tablename = 'migrator_reindex' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	if left, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if strings.Join(left, ",") != "migrator_reindex_i,migrator_reindex_keep_ccnew" {
		t.Fatalf("indexes left: %v", left)
	}
}
