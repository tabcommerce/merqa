//go:build unix

package main

import (
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5"

	"tabcommerce.io/platform/pgtest"
)

func TestPostgresUser(t *testing.T) {
	missing := paths{dir: t.TempDir() + "/missing"}
	if err := dropPrivileges(1234, &missing); err != nil || missing.cache != "" {
		t.Fatalf("non-root caller must not prepare a new identity or cache: %v, %q", err, missing.cache)
	}
	got, err := postgresUser(0)
	if err != nil || got == nil || got.Username != "nobody" || got.Uid == "0" || got.Gid == "0" {
		t.Fatalf("root with no existing owner must use nobody, got %v, %v", got, err)
	}
	if uid := os.Geteuid(); uid != 0 {
		want := strconv.Itoa(uid)
		if _, err := user.LookupId(want); err != nil {
			t.Skipf("test runner UID %s has no system account: %v", want, err)
		}
		got, err := postgresUser(uint32(uid))
		if err != nil || got == nil || got.Uid != want {
			t.Fatalf("root must reuse an existing non-root owner, got %v, %v; want UID %s", got, err, want)
		}
	}
}

func TestPortAndDSN(t *testing.T) {
	free := map[int]bool{61234: true, 61235: false}
	isFree := func(p int) bool { return free[p] }
	pick := func() (int, error) { return 62000, nil }
	cases := []struct {
		recorded, want int
	}{
		{61234, 61234}, // kept while free
		{61235, 62000}, // taken by something else: a new one
		{0, 62000},     // first start
	}
	for _, c := range cases {
		if got, err := choosePort(c.recorded, isFree, pick); err != nil || got != c.want {
			t.Errorf("choosePort(%d) = %d, %v; want %d", c.recorded, got, err, c.want)
		}
	}
	if _, err := choosePort(0, isFree, func() (int, error) { return 0, errors.New("no ports") }); err == nil {
		t.Error("a failed pick must fail")
	}

	dsn := dsnFor(61234)
	if err := pgtest.Validate(dsn); err != nil {
		t.Fatalf("dsnFor: %s: %v", dsn, err)
	}
	if port := portOf(dsn); port != 61234 {
		t.Errorf("portOf(%s) = %d", dsn, port)
	}
	if portOf("") != 0 || portOf("not a url") != 0 {
		t.Error("portOf must return 0 for a missing or broken DSN")
	}
}

func TestGateReusesLegacyRootArchiveWithoutChangingItsCache(t *testing.T) {
	p := tempPaths(t)
	legacy := filepath.Join(p.dir, "home", ".embedded-postgres-go")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	const archive = "embedded-postgres-binaries-linux-amd64-18.3.0.txz"
	if err := os.WriteFile(filepath.Join(legacy, archive), []byte("cached archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	gateDir := filepath.Join(p.root, "tmp", "pgtest-gates")
	gate := paths{dir: gateDir, cache: filepath.Join(gateDir, "cache")}
	if err := reuseGateArchive(gate); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(gate.cache, archive))
	if err != nil || string(got) != "cached archive" {
		t.Fatalf("legacy offline archive not available in the private cache: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(p.dir, "cache")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("gate provisioning touched the ordinary cluster's cache: %v", err)
	}
}

// writeArchive installs an archive as runner-handoff.sh does: mode 0444 exactly,
// whatever umask the tests run under (the Runner's gate wrappers use 077).
func writeArchive(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := errors.Join(os.WriteFile(path, content, 0o444), os.Chmod(path, 0o444)); err != nil {
		t.Fatal(err)
	}
}

// The Runner's archive is installed 0444 root in the ordinary cluster's home
// (apps/bridge/v2/tools/runner-handoff.sh), and gate-up reuses it only after
// dropping to the cluster account. That account may read it but neither owns
// nor can write it, so the kernel refuses the hard link (fs.protected_hardlinks).
func TestGateCopiesAnArchiveItMayReadButNotHardLink(t *testing.T) {
	const archive = "embedded-postgres-binaries-linux-amd64-18.3.0.txz"
	content := []byte(strings.Repeat("cached archive bytes\n", 4096))
	fixture := func(t *testing.T) (source string, gate paths) {
		t.Helper()
		p := tempPaths(t)
		legacy := filepath.Join(p.dir, "home", ".embedded-postgres-go")
		if err := os.MkdirAll(legacy, 0o755); err != nil {
			t.Fatal(err)
		}
		source = filepath.Join(legacy, archive)
		writeArchive(t, source, content)
		gateDir := filepath.Join(p.root, "tmp", "pgtest-gates")
		return source, paths{dir: gateDir, cache: filepath.Join(gateDir, "cache")}
	}
	refuse := func(t *testing.T, errno syscall.Errno) {
		t.Helper()
		link := linkArchive
		linkArchive = func(from, to string) error { return &os.LinkError{Op: "link", Old: from, New: to, Err: errno} }
		t.Cleanup(func() { linkArchive = link })
	}
	cached := func(t *testing.T, gate paths) []string {
		t.Helper()
		entries, err := os.ReadDir(gate.cache)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		names := make([]string, len(entries))
		for i, entry := range entries {
			names[i] = entry.Name()
		}
		return names
	}
	for name, errno := range map[string]syscall.Errno{"not the owner": syscall.EPERM, "another filesystem": syscall.EXDEV} {
		t.Run(name, func(t *testing.T) {
			source, gate := fixture(t)
			refuse(t, errno)
			if err := reuseGateArchive(gate); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(gate.cache, archive))
			if err != nil || string(got) != string(content) {
				t.Fatalf("archive not copied into the private cache: %d bytes, %v", len(got), err)
			}
			if names := cached(t, gate); len(names) != 1 {
				t.Fatalf("the private cache must hold only the archive, got %v", names)
			}
			copied, err := os.Stat(filepath.Join(gate.cache, archive))
			if err != nil || copied.Mode().Perm() != 0o644 {
				t.Fatalf("copied archive must be an ordinary readable file: %v, %v", copied.Mode(), err)
			}
			original, err := os.Stat(source)
			if err != nil || os.SameFile(original, copied) || original.Mode().Perm() != 0o444 {
				t.Fatalf("the ordinary cluster's archive must stay as it was: %v, %v", original.Mode(), err)
			}
			if kept, err := os.ReadFile(source); err != nil || string(kept) != string(content) {
				t.Fatalf("source archive changed: %v", err)
			}
		})
	}
	t.Run("a real cross-device link", func(t *testing.T) {
		source, gate := fixture(t)
		other, err := os.MkdirTemp("/dev/shm", "testdb-archive-")
		if err != nil {
			t.Skipf("no second filesystem to link from: %v", err)
		}
		t.Cleanup(func() { os.RemoveAll(other) })
		var here, there syscall.Stat_t
		if err := errors.Join(syscall.Stat(filepath.Dir(source), &here), syscall.Stat(other, &there)); err != nil || here.Dev == there.Dev {
			t.Skipf("/dev/shm is not a separate filesystem here: %v", err)
		}
		// The legacy cache directory itself lives on the other filesystem.
		moved := filepath.Join(other, archive)
		writeArchive(t, moved, content)
		if err := errors.Join(os.RemoveAll(filepath.Dir(source)), os.Symlink(other, filepath.Dir(source))); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(moved, filepath.Join(t.TempDir(), archive)); !errors.Is(err, syscall.EXDEV) {
			t.Fatalf("fixture does not cross a filesystem boundary: %v", err)
		}
		if err := reuseGateArchive(gate); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(gate.cache, archive)); err != nil || string(got) != string(content) {
			t.Fatalf("archive not copied across filesystems: %d bytes, %v", len(got), err)
		}
	})
	t.Run("an unreadable archive leaves nothing behind", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads any archive")
		}
		source, gate := fixture(t)
		refuse(t, syscall.EPERM)
		if err := os.Chmod(source, 0); err != nil {
			t.Fatal(err)
		}
		err := reuseGateArchive(gate)
		if !errors.Is(err, syscall.EPERM) || !errors.Is(err, syscall.EACCES) || !strings.Contains(err.Error(), archive) {
			t.Fatalf("want the refused link and the failed copy of %s, got %v", archive, err)
		}
		if names := cached(t, gate); len(names) != 0 {
			t.Fatalf("a failed copy must not leave a partial archive, got %v", names)
		}
	})
}

func TestGateDatabasesFollowCandidateWithoutReusingOrChangingOtherDatabases(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("initdb cannot run as root; this test starts its own cluster")
	}
	home, _ := os.UserHomeDir()
	if found, _ := filepath.Glob(filepath.Join(home, ".embedded-postgres-go", "embedded-postgres-binaries-*-18.*")); len(found) == 0 {
		t.Skip("PostgreSQL 18 binaries not downloaded on this machine; pnpm test:db downloads them")
	}
	p := tempPaths(t)
	t.Chdir(p.root)
	t.Setenv("POSTGRES_DSN", "")
	t.Setenv("MIGRATIONS_DIR", "")
	t.Setenv("DB_ROLES", "")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.work", "")
	if err := os.MkdirAll("db/migrations", 0o755); err != nil {
		t.Fatal(err)
	}
	write("db/migrations/000001_initial.up.sql", "SELECT 1;")
	write("db/migrations/000002_base.up.sql", "CREATE TABLE base_fixture (id int);")
	const high = "db/migrations/000003_high.up.sql"
	write(high, "CREATE TABLE high_fixture (id int);")
	if err := run([]string{"up"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := run([]string{"down"}); err != nil {
			t.Error(err)
		}
	})
	ordinary, err := os.ReadFile(p.dsn)
	if err != nil {
		t.Fatal(err)
	}
	gateUp := func(token string) string {
		t.Helper()
		if err := run([]string{"gate-up", token}); err != nil {
			t.Fatal(err)
		}
		return os.Getenv("POSTGRES_DSN") // the DSN given to the real migrator
	}
	a := gateUp("0000000000000001")
	gateDir := filepath.Join(p.root, "tmp", "pgtest-gates")
	t.Cleanup(func() {
		if err := stop(paths{data: filepath.Join(gateDir, "data"), runtime: filepath.Join(gateDir, "runtime")}); err != nil {
			t.Error(err)
		}
	})
	// An old/malformed DSN must not trigger a new startup over the live cluster.
	write(filepath.Join(gateDir, "dsn"), "not a DSN\n")
	if err := os.Remove(high); err != nil {
		t.Fatal(err)
	}
	b := gateUp("0000000000000002")
	if err := run([]string{"gate-up", "0000000000000002"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("an existing gate database must not be reused or reset: %v", err)
	}
	c := gateUp("0000000000000003")
	if portOf(a) == portOf(strings.TrimSpace(string(ordinary))) || b == c {
		t.Fatal("Woo invocations must neither share the ordinary cluster nor reuse one another's database")
	}
	if portOf(a) != portOf(b) || portOf(b) != portOf(c) {
		t.Fatal("existing Woo gate server was replaced instead of creating independent databases in it")
	}
	check := func(dsn string, version int, prefix string) string {
		t.Helper()
		if err := pgtest.Validate(dsn); err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(t.Context())
		var database string
		var got int
		var dirty bool
		err = conn.QueryRow(t.Context(), "SELECT current_database(),version,dirty FROM schema_migrations").Scan(&database, &got, &dirty)
		if err != nil || got != version || dirty || !strings.HasPrefix(database, prefix) {
			t.Fatalf("database=%s version=%d dirty=%t err=%v, want clean %s at %d", database, got, dirty, err, prefix, version)
		}
		return database
	}
	check(a, 3, "projectw_test_3_")
	check(c, 2, "projectw_test_2_")
	name := check(b, 2, "projectw_test_2_")
	if err := run([]string{"gate-drop", "projectw_test"}); err == nil {
		t.Fatal("gate cleanup accepted the ordinary database name")
	}
	if err := run([]string{"gate-drop", name}); err != nil {
		t.Fatal(err)
	}
	if conn, err := pgx.Connect(t.Context(), b); err == nil {
		conn.Close(t.Context())
		t.Fatal("finished gate database still exists")
	}
	check(a, 3, "projectw_test_3_")
	check(c, 2, "projectw_test_2_")
	check(strings.TrimSpace(string(ordinary)), 3, "projectw_test")
	if got, err := os.ReadFile(p.dsn); err != nil || string(got) != string(ordinary) {
		t.Fatalf("ordinary DSN file changed or unreadable: %v", err)
	}
}

func TestUpReconcilesMigrations(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("initdb cannot run as root; this test starts its own cluster")
	}
	home, _ := os.UserHomeDir()
	if found, _ := filepath.Glob(filepath.Join(home, ".embedded-postgres-go", "embedded-postgres-binaries-*-18.*")); len(found) == 0 {
		t.Skip("PostgreSQL 18 binaries not downloaded on this machine; pnpm test:db downloads them")
	}
	p := tempPaths(t)
	t.Chdir(p.root)
	t.Setenv("POSTGRES_DSN", "")
	t.Setenv(pgtest.OverrideEnv, "")
	t.Setenv("MIGRATIONS_DIR", "")
	t.Setenv("DB_ROLES", "")
	t.Setenv("PW_TESTDB_TMPFS", "1")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.work", "")
	if err := os.MkdirAll("db/migrations", 0o755); err != nil {
		t.Fatal(err)
	}
	write("db/migrations/000001_initial.up.sql", "SELECT 1;")
	const migration = "db/migrations/000002_branch.up.sql"
	write(migration, "CREATE TABLE branch_old (id int);")
	if err := run(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := run([]string{"down"}); err != nil {
			t.Error(err)
		}
	})
	marker := filepath.Join(p.dir, "tmpfs")
	temporary, err := os.Readlink(marker)
	if err != nil || filepath.Dir(temporary) != "/tmp" || !strings.HasPrefix(filepath.Base(temporary), "merqa-pgtest-") {
		t.Fatalf("temporary database location = %q, err = %v", temporary, err)
	}
	dsn, err := pgtest.DSN()
	if err != nil {
		t.Fatal(err)
	}
	withDB := func(t *testing.T, f func(*pgx.Conn)) {
		t.Helper()
		conn, err := pgx.Connect(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(t.Context())
		f(conn)
	}
	up := func(t *testing.T) {
		t.Helper()
		if err := run([]string{"up"}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(t *testing.T, wantOld, wantNew, wantMarker bool) {
		t.Helper()
		withDB(t, func(conn *pgx.Conn) {
			var version int
			var dirty, old, newTable, marker bool
			if err := conn.QueryRow(t.Context(), `SELECT version, dirty, to_regclass('branch_old') IS NOT NULL,
				to_regclass('branch_new') IS NOT NULL, to_regclass('fixture_marker') IS NOT NULL FROM schema_migrations`).
				Scan(&version, &dirty, &old, &newTable, &marker); err != nil {
				t.Fatal(err)
			}
			if version != 2 || dirty || old != wantOld || newTable != wantNew || marker != wantMarker {
				t.Fatalf("after up: version=%d dirty=%t old=%t new=%t marker=%t; want version=2 dirty=false old=%t new=%t marker=%t",
					version, dirty, old, newTable, marker, wantOld, wantNew, wantMarker)
			}
		})
	}
	change := func(t *testing.T, sql string) {
		t.Helper()
		withDB(t, func(conn *pgx.Conn) {
			if _, err := conn.Exec(t.Context(), sql); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("matching migrations keep the database", func(t *testing.T) {
		change(t, "CREATE TABLE fixture_marker (id int)")
		up(t)
		check(t, true, false, true)
	})
	t.Run("different SQL at the same version rebuilds", func(t *testing.T) {
		write(migration, "CREATE TABLE branch_new (id int);")
		up(t)
		check(t, false, true, false)
	})
	t.Run("a higher database version rebuilds even with the same digest", func(t *testing.T) {
		change(t, "UPDATE schema_migrations SET version = 264; CREATE TABLE IF NOT EXISTS fixture_marker (id int)")
		up(t)
		check(t, false, true, false)
	})
	t.Run("a dirty database rebuilds even with the same digest", func(t *testing.T) {
		change(t, "UPDATE schema_migrations SET version = 2, dirty = true; CREATE TABLE IF NOT EXISTS fixture_marker (id int)")
		up(t)
		check(t, false, true, false)
	})
	t.Run("up recovers after a drop without replacing the server", func(t *testing.T) {
		admin, err := pgx.Connect(t.Context(), localDSN(portOf(dsn), "postgres"))
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close(t.Context())
		if _, err := admin.Exec(t.Context(), "DROP DATABASE projectw_test"); err != nil {
			t.Fatal(err)
		}
		up(t)
		if err := admin.Ping(t.Context()); err != nil {
			t.Fatalf("up replaced the embedded server: %v", err)
		}
		check(t, false, true, false)
	})

	// Mode changes apply to the next start. Down still cleans the selected data
	// directory even if the caller now disables tmpfs.
	t.Setenv("PW_TESTDB_TMPFS", "0")
	if err := run([]string{"down"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{marker, temporary} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("temporary database path still present: %s (%v)", path, err)
		}
	}
}
