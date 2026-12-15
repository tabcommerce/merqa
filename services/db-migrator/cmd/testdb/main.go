//go:build unix

// Command testdb runs this worktree's test database: an embedded PostgreSQL 18
// (real server binaries, downloaded once per machine) with its data in the
// worktree's ignored tmp/pgtest or a private directory on /tmp. Tests find it through tmp/pgtest/dsn
// (packages/go/platform/pgtest); PROJECTW_TEST_DSN still overrides it.
//
//	go run ./services/db-migrator/cmd/testdb [up]    start it unless running, migrate projectw_test, print the DSN
//	go run ./services/db-migrator/cmd/testdb status  print the DSN when running
//	go run ./services/db-migrator/cmd/testdb down    stop it and remove any temporary data
//
// The server keeps running after up, so pgtest's migrated-schema slots stay
// warm between test runs. Nothing it holds has to survive a crash: fsync and
// full-page writes are off.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"tabcommerce.io/db-migrator/internal/bootstrap"
	"tabcommerce.io/platform/pgtest"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "testdb:", err)
		os.Exit(1)
	}
}

type paths struct{ root, dir, data, runtime, dsn, log, cache string }

func layout(gate bool) (paths, error) {
	dir, err := os.Getwd()
	if err != nil {
		return paths{}, err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return paths{}, errors.New("go.work not found above the current directory")
		}
		dir = parent
	}
	base := filepath.Join(dir, filepath.Dir(pgtest.DSNFile))
	dsn := filepath.Join(dir, pgtest.DSNFile)
	if gate {
		base += "-gates"
		dsn = "" // The gate cluster's source of truth is PostgreSQL's postmaster.pid.
	}
	return paths{root: dir, dir: base, data: filepath.Join(base, "data"), runtime: filepath.Join(base, "runtime"),
		dsn: dsn, log: filepath.Join(base, "postgres.log")}, nil
}

var gateToken = regexp.MustCompile(`^[0-9a-f]{16}$`)

func run(args []string) error {
	if len(args) == 0 {
		args = []string{"up"}
	}
	gate := args[0] == "gate-up" || args[0] == "gate-drop"
	if gate {
		if len(args) != 2 || (args[0] == "gate-up" && !gateToken.MatchString(args[1])) ||
			(args[0] == "gate-drop" && !pgtest.IsGateDatabase(args[1])) {
			return errors.New("usage: testdb gate-up <16 hex digits> | gate-drop <reserved Woo gate database name>")
		}
	} else if len(args) != 1 {
		return errors.New("usage: testdb [up] | status | down")
	}
	p, err := layout(gate)
	if err != nil {
		return err
	}
	euid := os.Geteuid()
	if euid == 0 {
		// Keep the local test DSN readable even with a restrictive root umask.
		syscall.Umask(0o022)
	}
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return err
	}
	if err := dropPrivileges(euid, &p); err != nil {
		return fmt.Errorf("drop test database privileges: %w", err)
	}
	// One command at a time per worktree: two ups must not both start a server.
	lock, err := os.OpenFile(filepath.Join(p.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if gate {
		return runGate(p, args)
	}
	marker := filepath.Join(p.dir, "tmpfs")
	identity := sha256.Sum256([]byte(p.dir))
	tempPrefix := fmt.Sprintf("merqa-pgtest-%x-", identity[:8])
	temporary, err := tempDataRoot(marker, tempPrefix)
	if err != nil {
		return err
	}
	raw, _ := os.ReadFile(p.dsn)
	port := portOf(strings.TrimSpace(string(raw)))
	var running bool
	if temporary != "" {
		p.data = filepath.Join(temporary, "data")
		// Start can be interrupted before it writes the DSN. Use the pid
		// file in this case too, and never replace a live runtime.
		livePort, err := gatePort(p)
		if err != nil {
			return err
		}
		if livePort > 0 {
			port, running = livePort, true
		}
	} else {
		running = port > 0 && serverRunning(p, port)
	}
	dsn := dsnFor(port)
	switch args[0] {
	case "status":
		if !running {
			fmt.Println("stopped")
			return nil
		}
		fmt.Println(dsn)
		return nil
	case "down":
		if running {
			if err := stop(p); err != nil {
				return err
			}
		}
		if temporary != "" {
			if err := os.RemoveAll(temporary); err != nil {
				return err
			}
			return os.Remove(marker)
		}
		return nil
	case "up":
		if !running {
			if temporary == "" && useTmpfs() {
				temporary, err = os.MkdirTemp("/tmp", tempPrefix)
				if err != nil {
					return err
				}
				if err := os.Symlink(temporary, marker); err != nil {
					return errors.Join(err, os.Remove(temporary))
				}
				p.data = filepath.Join(temporary, "data")
			}
			if dsn, err = start(p, port); err != nil {
				return err
			}
		}
		if dsn, err = ensureUTF8(p, dsn); err != nil {
			return err
		}
		if err := migrate(p, dsn); err != nil {
			return err
		}
		if running && strings.TrimSpace(string(raw)) != dsn {
			if err := os.WriteFile(p.dsn, []byte(dsn+"\n"), 0o644); err != nil {
				return err
			}
		}
		fmt.Println(dsn)
		return nil
	default:
		return fmt.Errorf("unknown command %q; usage: testdb up | status | down", args[0])
	}
}

func useTmpfs() bool {
	switch os.Getenv("PW_TESTDB_TMPFS") {
	case "1":
		return true
	case "0":
		return false
	default:
		return tmpfsAvailable()
	}
}

func tempDataRoot(marker, prefix string) (string, error) {
	target, err := os.Readlink(marker)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(filepath.Base(target), prefix) || filepath.Dir(target) != "/tmp" || filepath.Clean(target) != target {
		return "", fmt.Errorf("invalid temporary PostgreSQL directory in %s", marker)
	}
	st, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return "", os.Remove(marker)
	}
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode().Perm() != 0o700 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return "", fmt.Errorf("temporary PostgreSQL directory is not a private directory owned by this user: %s", target)
	}
	return target, nil
}

func postgresUser(dirOwner uint32) (*user.User, error) {
	if dirOwner == 0 {
		return user.Lookup("nobody")
	}
	return user.LookupId(strconv.FormatUint(uint64(dirOwner), 10))
}

// Only hand over an empty directory. Never recursively chown files in a
// worktree; an existing unprivileged cluster keeps its owner instead.
func dropPrivileges(euid int, p *paths) error {
	if euid != 0 {
		return nil
	}
	dir := p.dir
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), dir)
	defer f.Close()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	account, err := postgresUser(st.Uid)
	if err != nil {
		return err
	}
	uid, uidErr := strconv.Atoi(account.Uid)
	gid, gidErr := strconv.Atoi(account.Gid)
	if uidErr != nil || gidErr != nil || uid <= 0 || gid <= 0 {
		return fmt.Errorf("%s does not have a non-root UID and GID", account.Username)
	}
	if st.Uid == 0 {
		if _, err := f.Readdirnames(1); !errors.Is(err, io.EOF) {
			if err != nil {
				return err
			}
			return fmt.Errorf("%s is nonempty and owned by root; move the old test database aside and retry", dir)
		}
		if err := f.Chown(uid, gid); err != nil {
			return err
		}
	}
	if err := syscall.Setgroups(nil); err != nil {
		return err
	}
	if err := syscall.Setgid(gid); err != nil {
		return err
	}
	// nobody normally has no home; the caller's cache may be root-only.
	p.cache = filepath.Join(dir, "cache")
	return syscall.Setuid(uid)
}

// start runs the server on the recorded port when it is free, else on a new
// one, and records the DSN. Never called while the server runs: Start replaces
// the runtime directory its binaries live in.
func start(p paths, recorded int) (string, error) {
	port, err := choosePort(recorded, portFree, freePort)
	if err != nil {
		return "", err
	}
	logFile, err := os.OpenFile(p.log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", err
	}
	defer logFile.Close()
	db := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V18).Port(uint32(port)).
		// The server must be reachable even if an interrupted up dropped projectw_test.
		Database("postgres").Username("postgres").Password("postgres").
		// Not the shell's locale: without LANG initdb would pick SQL_ASCII.
		Encoding("UTF8").Locale("C.UTF-8").
		DataPath(p.data).RuntimePath(p.runtime).CachePath(p.cache).
		StartTimeout(2 * time.Minute).Logger(logFile).
		StartParameters(map[string]string{
			"fsync": "off", "full_page_writes": "off", "synchronous_commit": "off",
			// Parallel Go packages share this server and up to 64 schema slots.
			"max_connections": "400", "shared_buffers": "256MB",
		}))
	if err := db.Start(); err != nil {
		return "", err
	}
	dsn := dsnFor(port)
	if p.dsn != "" {
		if err := os.WriteFile(p.dsn, []byte(dsn+"\n"), 0o644); err != nil {
			return "", err
		}
	}
	return dsn, nil
}

func stop(p paths) error {
	out, err := exec.Command(filepath.Join(p.runtime, "bin", "pg_ctl"), "stop", "-w", "-m", "fast", "-D", p.data).CombinedOutput()
	if err != nil {
		return fmt.Errorf("pg_ctl stop: %v: %s", err, out)
	}
	return nil
}

// ensureUTF8 rebuilds a running test database that is not UTF8 (one testdb
// initialized with the shell's locale before it fixed the encoding) and
// returns the DSN of the one to use. Its data is disposable.
func ensureUTF8(p paths, dsn string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := connectWorktree(ctx, p, portOf(dsn))
	if err != nil {
		return "", err
	}
	var encoding string
	err = conn.QueryRow(ctx, "SHOW server_encoding").Scan(&encoding)
	conn.Close(ctx)
	if err != nil {
		return "", err
	}
	if encoding == "UTF8" {
		return dsn, nil
	}
	fmt.Fprintf(os.Stderr, "testdb: rebuilding the %s test database as UTF8\n", encoding)
	if err := stop(p); err != nil {
		return "", err
	}
	if err := os.RemoveAll(p.data); err != nil {
		return "", err
	}
	return start(p, portOf(dsn))
}

// The gate cluster lock serializes startup, creation and drop, not the tests.
func runGate(p paths, args []string) error {
	port, err := gatePort(p)
	if err != nil {
		return err
	}
	if args[0] == "gate-up" {
		if port == 0 {
			if err := reuseGateArchive(p); err != nil {
				return err
			}
			dsn, err := start(p, 0)
			if err != nil {
				return err
			}
			port = portOf(dsn)
		}
		return createGateDatabase(p, port, args[1])
	}
	if port == 0 {
		return errors.New("Woo gate PostgreSQL is not running; cannot drop its database")
	}
	ctx := context.Background()
	admin, err := connectWorktree(ctx, p, port)
	if err != nil {
		return err
	}
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, "DROP DATABASE "+pgx.Identifier{args[1]}.Sanitize())
	return err
}

// Never run embedded-postgres Start over a live runtime. PostgreSQL records
// its PID and port before accepting connections, independently of testdb.
func gatePort(p paths) (int, error) {
	file := filepath.Join(p.data, "postmaster.pid")
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	lines := strings.SplitN(string(raw), "\n", 5)
	pid, err := strconv.Atoi(lines[0])
	if err != nil || pid <= 0 || len(lines) < 4 {
		return 0, fmt.Errorf("cannot verify Woo gate PostgreSQL pid file %s; refusing to start over it", file)
	}
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return 0, nil
	} else if err != nil {
		return 0, fmt.Errorf("cannot inspect Woo gate PostgreSQL PID %d: %w", pid, err)
	}
	port, err := strconv.Atoi(lines[3])
	if err != nil || port < 1 || port > 65535 || !serverRunning(p, port) {
		return 0, fmt.Errorf("Woo gate PostgreSQL PID %d is live but its port or data directory cannot be verified; refusing to replace its runtime", pid)
	}
	return port, nil
}

// With a root caller the two clusters use per-worktree caches after dropping
// privileges. Reuse a readable archive from the current or legacy cache so an
// offline Runner need not warm the binary again. Runtime and data stay separate.
func reuseGateArchive(p paths) error {
	if p.cache == "" {
		return nil // both clusters already use the invoking account's cache
	}
	ordinary := filepath.Join(filepath.Dir(p.dir), "pgtest")
	pattern := "embedded-postgres-binaries-*-" + string(embeddedpostgres.V18) + ".txz"
	for _, dir := range []string{filepath.Join(ordinary, "cache"), filepath.Join(ordinary, "home", ".embedded-postgres-go")} {
		archives, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return err
		}
		for _, archive := range archives {
			if stat, err := os.Lstat(archive); err != nil || !stat.Mode().IsRegular() {
				continue
			}
			if err := os.MkdirAll(p.cache, 0o755); err != nil {
				return err
			}
			if err := reuseArchive(archive, filepath.Join(p.cache, filepath.Base(archive))); err != nil {
				return fmt.Errorf("reuse PostgreSQL binary archive in gate cache: %w", err)
			}
		}
	}
	return nil
}

var linkArchive = os.Link

// The caller has already dropped to the cluster account. The kernel refuses to
// hard-link a file that account neither owns nor can write
// (fs.protected_hardlinks), and a cache on another filesystem cannot be linked
// at all. An archive it can read is copied instead.
func reuseArchive(archive, target string) error {
	linked := linkArchive(archive, target)
	if linked == nil || errors.Is(linked, os.ErrExist) {
		return nil
	}
	if err := copyArchive(archive, target); err != nil {
		return errors.Join(linked, err)
	}
	return nil
}

// copyArchive publishes target only as a complete, synced file whose bytes on
// disk match what was read from archive.
func copyArchive(archive, target string) (err error) {
	source, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer source.Close()
	temporary, err := os.CreateTemp(filepath.Dir(target), ".reuse-*")
	if err != nil {
		return err
	}
	defer func() {
		temporary.Close()
		if err != nil {
			os.Remove(temporary.Name())
		}
	}()
	read, written := sha256.New(), sha256.New()
	size, err := io.Copy(temporary, io.TeeReader(source, read))
	if err != nil {
		return err
	}
	if err = errors.Join(temporary.Chmod(0o644), temporary.Sync()); err != nil {
		return err
	}
	if _, err = temporary.Seek(0, io.SeekStart); err != nil {
		return err
	}
	stored, err := io.Copy(written, temporary)
	if err != nil {
		return err
	}
	stat, err := source.Stat()
	if err != nil {
		return err
	}
	if stat.Size() != size || stored != size || !bytes.Equal(read.Sum(nil), written.Sum(nil)) {
		return fmt.Errorf("copy of %s is incomplete: source %d bytes, read %d, stored %d", archive, stat.Size(), size, stored)
	}
	if err = os.Rename(temporary.Name(), target); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func createGateDatabase(p paths, port int, token string) error {
	dir := filepath.Join(p.root, "db", "migrations")
	latest, digest, err := pgtest.MigrationFingerprint(dir)
	if err != nil {
		return err
	}
	ctx := context.Background()
	admin, err := connectWorktree(ctx, p, port)
	if err != nil {
		return err
	}
	defer admin.Close(ctx)
	name := fmt.Sprintf("%s_%d_%.12s_%s", pgtest.Database, latest, digest, token)
	ident := pgx.Identifier{name}.Sanitize()
	// A collision is an error, never a reason to reuse or replace a database.
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		return fmt.Errorf("create gate database: %w", err)
	}
	dsn := localDSN(port, name)
	if err = applyMigrations(dir, dsn); err == nil {
		if ok, checkErr := matchesVersion(ctx, dsn, latest); checkErr != nil {
			err = checkErr
		} else if !ok {
			err = fmt.Errorf("gate database %s did not reach clean migration version %d", name, latest)
		}
	}
	if err != nil {
		_, dropErr := admin.Exec(ctx, "DROP DATABASE "+ident)
		return errors.Join(err, dropErr)
	}
	fmt.Println(dsn)
	return nil
}

// migrate reuses a database only when its version and migration fingerprint
// agree. The fingerprint is a database comment, not part of the app schema.
func migrate(p paths, dsn string) error {
	dir := filepath.Join(p.root, "db", "migrations")
	latest, digest, err := pgtest.MigrationFingerprint(dir)
	if err != nil {
		return err
	}
	ctx := context.Background()
	admin, err := connectWorktree(ctx, p, portOf(dsn))
	if err != nil {
		return err
	}
	defer admin.Close(ctx)
	var recorded string
	err = admin.QueryRow(ctx, `SELECT coalesce(shobj_description(oid, 'pg_database'), '') FROM pg_database WHERE datname = $1`, pgtest.Database).Scan(&recorded)
	exists := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	current := false
	if exists && recorded == digest {
		current, err = matchesVersion(ctx, dsn, latest)
		if err != nil {
			return err
		}
	}
	name := pgx.Identifier{pgtest.Database}.Sanitize()
	if !current {
		if exists {
			fmt.Fprintln(os.Stderr, "testdb: rebuilding projectw_test (migration fingerprint or version differs, or database is dirty)")
			if _, err := admin.Exec(ctx, "DROP DATABASE "+name); err != nil {
				return fmt.Errorf("drop stale test database: %w", err)
			}
		}
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
			return fmt.Errorf("create test database: %w", err)
		}
	}

	// Use the regular migrator even when reusing the database: it initializes
	// and updates River and the event log separately from db/migrations.
	if err := applyMigrations(dir, dsn); err != nil || current {
		return err
	}
	if ok, err := matchesVersion(ctx, dsn, latest); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("test database did not reach clean migration version %d", latest)
	}
	// Only mark a fully migrated database. A failed/interrupted up will
	// otherwise leave no fingerprint and the next up will rebuild it.
	_, err = admin.Exec(ctx, fmt.Sprintf("COMMENT ON DATABASE %s IS '%s'", name, digest))
	return err
}

func applyMigrations(dir, dsn string) error {
	if err := os.Setenv("POSTGRES_DSN", dsn); err != nil {
		return err
	}
	if err := os.Setenv("MIGRATIONS_DIR", dir); err != nil {
		return err
	}
	return bootstrap.Run([]string{"up"})
}

func matchesVersion(ctx context.Context, dsn string, latest int64) (bool, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return false, err
	}
	defer conn.Close(ctx)
	var version int64
	var dirty bool
	err = conn.QueryRow(ctx, `SELECT version, dirty FROM public.schema_migrations`).Scan(&version, &dirty)
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "42P01") {
		return false, nil
	}
	return version == latest && !dirty, err
}

// choosePort keeps the recorded port while it is free (pgtest's slots are not
// tied to it, but a stable DSN is easier to read) and otherwise picks a new one.
func choosePort(recorded int, free func(int) bool, pick func() (int, error)) (int, error) {
	if recorded > 0 && free(recorded) {
		return recorded, nil
	}
	return pick()
}

func dsnFor(port int) string {
	return localDSN(port, pgtest.Database)
}

func localDSN(port int, database string) string {
	return fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%d/%s?sslmode=disable", port, database)
}

func portOf(dsn string) int {
	u, err := url.Parse(dsn)
	if err != nil || u.Port() == "" {
		return 0
	}
	port, _ := strconv.Atoi(u.Port())
	return port
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func serverRunning(p paths, port int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := connectWorktree(ctx, p, port)
	if err != nil {
		return false
	}
	conn.Close(ctx)
	return true
}

// Connect through the maintenance database to recover even if projectw_test
// is absent. A recorded port can be reused by another server; a local DSN
// naming projectw_test alone does not prove that it is safe to drop.
func connectWorktree(ctx context.Context, p paths, port int) (*pgx.Conn, error) {
	conn, err := pgx.Connect(ctx, localDSN(port, "postgres"))
	if err != nil {
		return nil, err
	}
	var dataDir string
	if err = conn.QueryRow(ctx, "SHOW data_directory").Scan(&dataDir); err == nil {
		want, wantErr := os.Stat(p.data)
		got, gotErr := os.Stat(dataDir)
		if wantErr == nil && gotErr == nil && os.SameFile(want, got) {
			return conn, nil
		}
		err = fmt.Errorf("PostgreSQL on port %d does not use this worktree's data directory", port)
	}
	conn.Close(ctx)
	return nil, err
}
