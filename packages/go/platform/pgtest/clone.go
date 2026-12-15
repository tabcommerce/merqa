package pgtest

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// StrategyEnv picks CREATE DATABASE's STRATEGY: file_copy (the default) or wal_log.
	StrategyEnv = "PGTEST_CLONE_STRATEGY"
	// StatsEnv names a file each test process appends one line of clone counts and times to.
	StatsEnv = "PGTEST_CLONE_STATS"
	// RebuildEnv makes the first clone of a process rebuild the template.
	RebuildEnv = "PGTEST_REBUILD_TEMPLATE"

	cloneLock      = 0x70677432 // advisory lock class: key 0 guards the template, any other key is a live process
	templatePrefix = "pgtest_tpl_"
	clonePrefix    = "pgtest_c_"
)

// DB returns a pool on a database of the test's own, cloned from the migrated
// template and dropped when the test ends. Calls from the same test or its
// subtests share that database.
func DB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return openClone(t, testDatabase(t))
}

// FreshDB returns a pool on a new clone that no other call shares.
func FreshDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return openClone(t, newClone(t))
}

// DSNFor is the connection string of the database DB(t) uses, for code under
// test that opens its own connections.
func DSNFor(t *testing.T) (string, error) {
	t.Helper()
	dsn, err := DSN()
	if err != nil {
		return "", err
	}
	return withDatabase(dsn, testDatabase(t))
}

func withDatabase(dsn, database string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", fmt.Errorf("clone requires a PostgreSQL URL")
	}
	q := u.Query()
	if q.Has("dbname") {
		q.Set("dbname", database)
		u.RawQuery = q.Encode()
	}
	u.Path = "/" + database
	u.RawPath = ""
	return u.String(), nil
}

type cloner struct {
	admin    *pgxpool.Pool // on the postgres database: a template must have no sessions
	live     *pgx.Conn     // holds the process's lock; kept here so it is never collected and closed
	template string
	key      int32
	strategy string
	seq      atomic.Int64

	mu     sync.Mutex
	byTest map[string]string // test name -> its database

	clones, drops        atomic.Int64
	cloneNanos, dropNano atomic.Int64
}

var theCloner = sync.OnceValues(func() (*cloner, error) {
	dsn, err := DSN()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Database = "postgres"
	cfg.MaxConns = 4
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	c := &cloner{admin: admin, byTest: map[string]string{}, strategy: "file_copy"}
	if s := os.Getenv(StrategyEnv); s != "" {
		if s != "file_copy" && s != "wal_log" {
			return nil, fmt.Errorf("unknown clone strategy %q", s)
		}
		c.strategy = s
	}
	set, err := migrations()
	if err != nil {
		return nil, err
	}
	root, err := repoRoot()
	if err != nil {
		return nil, err
	}
	// River and Watermill initialize schema outside db/migrations.
	digest := sha256.New()
	fmt.Fprintln(digest, set.digest)
	for _, path := range []string{"packages/go/platform/go.mod", "packages/go/platform/eventbus/bus.go", "packages/go/platform/riverqueue/client.go", "services/db-migrator/internal/bootstrap/run.go"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(digest, "%s %d\n", path, len(data))
		digest.Write(data)
	}
	c.template = fmt.Sprintf("%s%x", templatePrefix, digest.Sum(nil)[:12])

	// One session for the life of the process: it holds the lock that tells
	// other processes this one's databases are in use.
	live, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		return nil, err
	}
	c.live = live
	for held := false; !held; {
		c.key = rand.Int32N(1<<31-2) + 1
		if err := live.QueryRow(ctx, `SELECT pg_try_advisory_lock($1, $2)`, cloneLock, c.key).Scan(&held); err != nil {
			return nil, err
		}
	}
	if err := c.ensureTemplate(ctx, dsn); err != nil {
		return nil, err
	}
	c.reap(ctx)
	return c, nil
})

// ensureTemplate builds the template from the repository migrations unless
// one for these migrations exists. A template is never connected to, so any
// number of processes can clone it at once.
func (c *cloner) ensureTemplate(ctx context.Context, dsn string) error {
	conn, err := c.admin.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1, 0)`, cloneLock); err != nil {
		return err
	}
	defer conn.Exec(ctx, `SELECT pg_advisory_unlock($1, 0)`, cloneLock)
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)`, c.template).Scan(&exists); err != nil {
		return err
	}
	if exists && os.Getenv(RebuildEnv) != "" {
		id := pgx.Identifier{c.template}.Sanitize()
		if _, err := conn.Exec(ctx, "ALTER DATABASE "+id+" WITH IS_TEMPLATE false"); err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, "DROP DATABASE "+id); err != nil {
			return err
		}
		exists = false
	}
	if exists {
		return nil
	}
	// Migrate an empty database. A running shared test can hold sessions and
	// leave rows behind, so projectw_test cannot serve as the source.
	root, err := repoRoot()
	if err != nil {
		return err
	}
	stage := c.template + "_building"
	stageID := pgx.Identifier{stage}.Sanitize()
	target, err := withDatabase(dsn, stage)
	if err != nil {
		return err
	}
	// Recover a staging database left by an interrupted migration under the same lock.
	if _, err = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+stageID); err != nil {
		return err
	}
	if _, err = conn.Exec(ctx, "CREATE DATABASE "+stageID+" TEMPLATE template0"); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+stageID)
	cmd := osexec.CommandContext(ctx, "go", "run", "-trimpath", "./services/db-migrator/cmd", "up")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "POSTGRES_DSN="+target, "MIGRATIONS_DIR="+filepath.Join(root, "db", "migrations"), "DB_ROLES=")
	if log, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("migrate template: %w: %s", err, log)
	}
	ident := pgx.Identifier{c.template}.Sanitize()
	if _, err = conn.Exec(ctx, "CREATE DATABASE "+ident+" TEMPLATE "+stageID+" ALLOW_CONNECTIONS false IS_TEMPLATE true"); err != nil {
		return err
	}

	return nil
}

// reap drops the clones of processes that died before their cleanups ran.
func (c *cloner) reap(ctx context.Context) {
	conn, err := c.admin.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT datname FROM pg_database WHERE starts_with(datname, $1)`, clonePrefix)
	if err != nil {
		return
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, name := range names {
		var key int32
		var n int64
		if _, err := fmt.Sscanf(name, clonePrefix+"%d_%d", &key, &n); err != nil || key == c.key {
			continue
		}
		var dead bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1, $2)`, cloneLock, key).Scan(&dead); err != nil || !dead {
			continue
		}
		_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		_, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock($1, $2)`, cloneLock, key)
	}
}

func (c *cloner) create(ctx context.Context) (string, error) {
	name := fmt.Sprintf("%s%d_%d", clonePrefix, c.key, c.seq.Add(1))
	start := time.Now()
	_, err := c.admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE "+pgx.Identifier{c.template}.Sanitize()+" STRATEGY "+c.strategy)
	c.cloneNanos.Add(int64(time.Since(start)))
	c.clones.Add(1)
	return name, err
}

func (c *cloner) drop(name string) error {
	start := time.Now()
	_, err := c.admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	c.dropNano.Add(int64(time.Since(start)))
	c.drops.Add(1)
	c.writeStats()
	return err
}

// writeStats rewrites the process's line: a test binary has no exit hook
// without a TestMain, so the last drop leaves the totals.
func (c *cloner) writeStats() {
	path := os.Getenv(StatsEnv)
	if path == "" {
		return
	}
	wd, _ := os.Getwd()
	line := fmt.Sprintf("%s clones=%d clone_ms=%d drops=%d drop_ms=%d\n", wd, c.clones.Load(), c.cloneNanos.Load()/1e6, c.drops.Load(), c.dropNano.Load()/1e6)
	_ = os.WriteFile(fmt.Sprintf("%s.%d", path, c.key), []byte(line), 0o644)
}

func mustCloner(t *testing.T) *cloner {
	t.Helper()
	c, err := theCloner()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// newClone creates a database dropped when t ends.
func newClone(t *testing.T) string {
	t.Helper()
	c := mustCloner(t)
	name, err := c.create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.drop(name); err != nil {
			t.Error(err)
		}
	})
	return name
}

// testDatabase is the database of t's test: the one an enclosing test already
// has, else a new one owned by t.
func testDatabase(t *testing.T) string {
	t.Helper()
	c := mustCloner(t)
	c.mu.Lock()
	defer c.mu.Unlock()
	for name := t.Name(); ; {
		if db, ok := c.byTest[name]; ok {
			return db
		}
		i := strings.LastIndexByte(name, '/')
		if i < 0 {
			break
		}
		name = name[:i]
	}
	owner := t.Name()
	t.Cleanup(func() {
		c.mu.Lock()
		delete(c.byTest, owner)
		c.mu.Unlock()
	})
	db := newClone(t)
	c.byTest[owner] = db
	return db
}

func openClone(t *testing.T, database string) *pgxpool.Pool {
	t.Helper()
	dsn, err := DSN()
	if err != nil {
		t.Fatal(err)
	}
	target, err := withDatabase(dsn, database)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(target)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["synchronous_commit"] = "off"
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
