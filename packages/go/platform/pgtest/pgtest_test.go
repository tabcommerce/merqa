package pgtest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDSNPolicyRejectsRemoteHostsAndOtherDatabases(t *testing.T) {
	for _, tc := range []struct {
		dsn string
		ok  bool
	}{
		{"postgres://postgres:postgres@127.0.0.1:5432/projectw_test?sslmode=disable", true},
		{"postgres://postgres:postgres@localhost:5432/projectw_test", true},
		{"postgres://postgres:postgres@[::1]:5432/projectw_test", true},
		{"host=127.0.0.1 port=5432 user=postgres dbname=projectw_test", true},
		{"postgres://127.0.0.1:5432/projectw_test_175_123456abcdef_0000000000000001", true},
		{"postgres://127.0.0.1:5432/projectw_test_backup", false},
		{"postgres://127.0.0.1,db.example.com/projectw_test_175_123456abcdef_0000000000000001", false},
		{"postgres://postgres:postgres@127.0.0.1:5432/projectw", false},
		{"postgres://postgres:postgres@127.0.0.1:5432/postgres", false},
		{"postgres://postgres:postgres@db.example.com:5432/projectw_test", false},
		{"postgres://postgres:postgres@10.0.0.5:5432/projectw_test", false},
		{"postgres://postgres:postgres@127.0.0.1:5432/projectw_test?host=db.example.com", false},
		{"postgres://postgres:postgres@127.0.0.1:5432/projectw_test?dbname=projectw", false},
		{"postgres://postgres:postgres@127.0.0.1,db.example.com/projectw_test", false},
		{"host=db.example.com dbname=projectw_test", false},
	} {
		err := Validate(tc.dsn)
		if (err == nil) != tc.ok {
			t.Errorf("Validate(%q) = %v, want ok=%v", tc.dsn, err, tc.ok)
		}
	}
}

func TestAmbientPostgresDSNIsIgnored(t *testing.T) {
	t.Setenv("POSTGRES_DSN", "postgres://postgres:postgres@db.example.com:5432/projectw")
	t.Setenv(OverrideEnv, "")
	// Without an override the worktree's own server (or an error naming pnpm test:db) answers, never POSTGRES_DSN.
	if dsn, err := DSN(); strings.Contains(dsn, "db.example.com") || (err != nil && !strings.Contains(err.Error(), "pnpm test:db")) {
		t.Fatalf("DSN() = %q, %v; want the worktree's test database", dsn, err)
	}

	override := "postgres://postgres:postgres@localhost:5432/projectw_test?sslmode=disable"
	t.Setenv(OverrideEnv, override)
	if dsn, err := DSN(); err != nil || dsn != override {
		t.Fatalf("DSN() with a valid override = %q, %v", dsn, err)
	}

	t.Setenv(OverrideEnv, "postgres://postgres:postgres@127.0.0.1:5432/projectw")
	if _, err := DSN(); err == nil {
		t.Fatal("an override pointing at another database must be refused")
	}
}

func TestOutdatedSchemaFailsWithMigrateHint(t *testing.T) {
	pool := Pool(t)
	ctx := context.Background()

	repo, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckSchema(ctx, pool, filepath.Join(repo, "db", "migrations")); err != nil {
		t.Fatalf("the migrated test database must pass: %v", err)
	}

	ahead := t.TempDir()
	for _, name := range []string{"000001_a.up.sql", "000001_a.down.sql", "999999_future.up.sql"} {
		if err := os.WriteFile(filepath.Join(ahead, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err = CheckSchema(ctx, pool, ahead)
	if err == nil || !strings.Contains(err.Error(), "pnpm test:db") {
		t.Fatalf("CheckSchema against newer migrations = %v; want a pnpm test:db hint", err)
	}
}
