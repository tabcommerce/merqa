//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
)

// The test database is UTF8 whatever the shell's locale: initdb otherwise
// takes it from LANG, and a shell without one gets SQL_ASCII, where
// character-length checks count bytes and invalid UTF-8 is stored. A cluster
// made that way before is rebuilt on the next up.
func TestTestDatabaseIsUTF8(t *testing.T) {
	// This fixture calls embedded-postgres directly, bypassing the testdb CLI
	// privilege drop. initdb and postgres refuse to run as root.
	if os.Geteuid() == 0 {
		t.Skip("initdb cannot run as root; this test starts its own cluster")
	}
	home, _ := os.UserHomeDir()
	if found, _ := filepath.Glob(filepath.Join(home, ".embedded-postgres-go", "embedded-postgres-binaries-*-18.*")); len(found) == 0 {
		t.Skip("PostgreSQL 18 binaries not downloaded on this machine; pnpm test:db downloads them")
	}
	t.Setenv("LANG", "")
	t.Setenv("LC_ALL", "C")
	p := tempPaths(t)

	// A SQL_ASCII cluster as testdb made it before; rebuilding it starts a
	// new one under this LANG-less shell.
	port, _ := freePort()
	old := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V18).Port(uint32(port)).Database("projectw_test").Username("postgres").Password("postgres").
		DataPath(p.data).RuntimePath(p.runtime).Encoding("SQL_ASCII").Locale("C").StartTimeout(2 * time.Minute))
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stop(p) })
	if enc := encodingOf(t, localDSN(port, "postgres")); enc != "SQL_ASCII" {
		t.Fatalf("fixture cluster is %s", enc)
	}
	dsn, err := ensureUTF8(p, dsnFor(port))
	if err != nil {
		t.Fatal(err)
	}
	if enc := encodingOf(t, localDSN(portOf(dsn), "postgres")); enc != "UTF8" {
		t.Fatalf("an old SQL_ASCII test database stays %s after up", enc)
	}
	if again, err := ensureUTF8(p, dsn); err != nil || again != dsn {
		t.Fatalf("a UTF8 test database is left alone: %s, %v (was %s)", again, err, dsn)
	}
}

func tempPaths(t *testing.T) paths {
	t.Helper()
	root := t.TempDir()
	base := filepath.Join(root, "tmp", "pgtest")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	return paths{root: root, dir: base, data: filepath.Join(base, "data"), runtime: filepath.Join(base, "runtime"),
		dsn: filepath.Join(base, "dsn"), log: filepath.Join(base, "postgres.log")}
}

func encodingOf(t *testing.T, dsn string) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var enc string
	if err := conn.QueryRow(ctx, "SHOW server_encoding").Scan(&enc); err != nil {
		t.Fatal(err)
	}
	return enc
}
