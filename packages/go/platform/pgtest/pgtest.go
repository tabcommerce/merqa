// Package pgtest opens the local test database for database-backed tests.
//
// Tests ignore the ambient POSTGRES_DSN. The test DSN — PROJECTW_TEST_DSN,
// else tmp/pgtest/dsn from pnpm test:db — must name a local host and either
// projectw_test or a reserved Woo gate database. Tests fail, never skip,
// when the database is unreachable or its schema differs from db/migrations.
package pgtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	Database    = "projectw_test"
	OverrideEnv = "PROJECTW_TEST_DSN"
	// DSNFile, under the worktree root, names the worktree's embedded server
	// (services/db-migrator/cmd/testdb writes it).
	DSNFile = "tmp/pgtest/dsn"
)

var localHosts = map[string]bool{"127.0.0.1": true, "localhost": true, "::1": true}

var gateDatabase = regexp.MustCompile(`^projectw_test_[0-9]{1,19}_[0-9a-f]{12}_[0-9a-f]{16}$`)

// IsGateDatabase reports whether name is in the reserved namespace for one Woo gate run.
func IsGateDatabase(name string) bool { return gateDatabase.MatchString(name) }

// DSN is the test database: a validated PROJECTW_TEST_DSN from the
// environment, else the worktree's embedded server (DSNFile).
func DSN() (string, error) {
	source, dsn := OverrideEnv, os.Getenv(OverrideEnv)
	if dsn == "" {
		repo, err := repoRoot()
		if err != nil {
			return "", err
		}
		source = filepath.Join(repo, DSNFile)
		raw, err := os.ReadFile(source)
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("no test database: run pnpm test:db (it starts this worktree's embedded PostgreSQL), or set %s", OverrideEnv)
		}
		if err != nil {
			return "", err
		}
		dsn = strings.TrimSpace(string(raw))
	}
	if err := Validate(dsn); err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	return dsn, nil
}

// Validate accepts only a local host (every fallback included) and the test
// database, judged on the parsed config so URL options cannot redirect it.
func Validate(dsn string) error {
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return fmt.Errorf("invalid test database DSN: %w", err)
	}
	if cfg.Database != Database && !IsGateDatabase(cfg.Database) {
		return fmt.Errorf("test database must be %s or a migration-scoped Woo gate database, not %q", Database, cfg.Database)
	}
	hosts := []string{cfg.Host}
	for _, f := range cfg.Fallbacks {
		hosts = append(hosts, f.Host)
	}
	for _, host := range hosts {
		if !localHosts[host] {
			return fmt.Errorf("test database host must be local, not %q", host)
		}
	}
	return nil
}

// Pool returns a connection pool on this test's database clone.
func Pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return DB(t)
}

// PristinePool returns a separately migrated database clone.
func PristinePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return FreshDB(t)
}

var migrationFile = regexp.MustCompile(`^(\d+)_.+\.up\.sql$`)

// CheckSchema fails unless the database is clean at the newest migration in dir.
func CheckSchema(ctx context.Context, pool *pgxpool.Pool, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var latest int64
	for _, e := range entries {
		if m := migrationFile.FindStringSubmatch(e.Name()); m != nil {
			v, _ := strconv.ParseInt(m[1], 10, 64)
			latest = max(latest, v)
		}
	}
	var version int64
	var dirty bool
	err = pool.QueryRow(ctx, `SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty)
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "42P01", errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("test database %s has no migrations applied; run pnpm test:db", pool.Config().ConnConfig.Database)
	case err != nil:
		return err
	case dirty:
		return fmt.Errorf("test database %s is dirty at version %d; fix it, then run pnpm test:db", pool.Config().ConnConfig.Database, version)
	case version != latest:
		return fmt.Errorf("test database %s is at version %d but db/migrations is at %d; run pnpm test:db", pool.Config().ConnConfig.Database, version, latest)
	}
	return nil
}

// repoRoot is the directory holding go.work, found upward from the test's
// working directory.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("pgtest: go.work not found above the test directory")
		}
		dir = parent
	}
}

// Store initializes the clone with a merchant identity and an open storefront.
func Store(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var id uuid.UUID
	if err := tx.QueryRow(t.Context(), `INSERT INTO store_identity (store_id) VALUES (gen_random_uuid()) ON CONFLICT (singleton) DO UPDATE SET singleton=true RETURNING store_id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `INSERT INTO stores (name,password_enabled) VALUES ('test',false) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	return id
}

// IsolatedPool returns a fresh clone even if the caller already has a pool.
func IsolatedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return FreshDB(t)
}

type migrationSet struct {
	names, sql []string
	digest     string
	latest     int64
}

// migrations reads db/migrations once per test process.
var migrations = sync.OnceValues(func() (migrationSet, error) {
	root, err := repoRoot()
	if err != nil {
		return migrationSet{}, err
	}
	return readMigrationSet(filepath.Join(root, "db", "migrations"))
})

// MigrationFingerprint identifies the latest version and the names and SQL
// of all up migrations used to build the test database and schema slots.
func MigrationFingerprint(dir string) (latest int64, digest string, err error) {
	set, err := readMigrationSet(dir)
	return set.latest, set.digest, err
}

func readMigrationSet(dir string) (migrationSet, error) {
	var set migrationSet
	entries, err := os.ReadDir(dir)
	if err != nil {
		return set, err
	}
	hash := sha256.New()
	for _, entry := range entries {
		m := migrationFile.FindStringSubmatch(entry.Name())
		if m == nil || entry.IsDir() {
			continue
		}
		version, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return set, err
		}
		name := filepath.Join(dir, entry.Name())
		sql, err := os.ReadFile(name)
		if err != nil {
			return set, err
		}
		set.latest = max(set.latest, version)
		set.names = append(set.names, name)
		set.sql = append(set.sql, string(sql))
		fmt.Fprintf(hash, "%s %d\n%s", entry.Name(), len(sql), sql)
	}
	if len(set.names) == 0 {
		return set, fmt.Errorf("no up migrations in %s", dir)
	}
	set.digest = hex.EncodeToString(hash.Sum(nil))
	return set, nil
}
