package platformdb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/enginemetrics"
	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/storeidentity"
	"tabcommerce.io/platform/wake"
)

type PoolConfig struct {
	Jobs                           bool // Select the isolated worker pool in a composed runtime.
	CDNPurge                       bool
	DSN                            string
	ExpectedStoreID                string
	MaxConns                       int32
	explicitMax, explicitStatement bool
	// Session timeouts; zero leaves the server's setting. A DSN that names
	// the same parameter keeps its own value.
	StatementTimeout, LockTimeout, IdleInTransactionTimeout time.Duration
}

// DefaultIdleInTransactionTimeout caps idle-in-transaction sessions opened by PoolConfigFromEnv.
const DefaultIdleInTransactionTimeout = 60 * time.Second

// PoolConfigFromEnv sizes a service pool explicitly instead of pgxpool's
// max(4, NumCPU) (PLT-12): POSTGRES_MAX_CONNS (default maxConns),
// POSTGRES_STATEMENT_TIMEOUT (default statement), POSTGRES_LOCK_TIMEOUT
// (10s) and POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT (60s), as Go durations;
// "0" leaves the server's (or role's) setting.
func PoolConfigFromEnv(dsn string, getenv func(string) string, maxConns int32, statement time.Duration) (PoolConfig, error) {
	cfg := PoolConfig{CDNPurge: getenv("MERQA_HOST_PURGE_URL") != "", DSN: dsn, ExpectedStoreID: getenv("MERQA_STORE_ID"), MaxConns: maxConns, StatementTimeout: statement, LockTimeout: 10 * time.Second, IdleInTransactionTimeout: DefaultIdleInTransactionTimeout}
	if raw := getenv("POSTGRES_MAX_CONNS"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 || n > 1000 {
			return PoolConfig{}, fmt.Errorf("invalid POSTGRES_MAX_CONNS")
		}
		cfg.MaxConns = int32(n)
		cfg.explicitMax = true
	}
	for key, into := range map[string]*time.Duration{
		"POSTGRES_STATEMENT_TIMEOUT":           &cfg.StatementTimeout,
		"POSTGRES_LOCK_TIMEOUT":                &cfg.LockTimeout,
		"POSTGRES_IDLE_IN_TRANSACTION_TIMEOUT": &cfg.IdleInTransactionTimeout,
	} {
		raw := getenv(key)
		if raw == "" {
			continue
		}
		d, err := time.ParseDuration(raw)
		if raw == "0" {
			d, err = 0, nil
		}
		if err != nil || d < 0 {
			return PoolConfig{}, fmt.Errorf("invalid %s", key)
		}
		*into = d
		if key == "POSTGRES_STATEMENT_TIMEOUT" {
			cfg.explicitStatement = true
		}
	}
	return cfg, nil
}

func (cfg PoolConfig) pgx() (*pgxpool.Config, error) {
	poolConfig, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse postgres dsn: %w", err)
	}
	if cfg.MaxConns > 0 {
		poolConfig.MaxConns = cfg.MaxConns
	}
	params := poolConfig.ConnConfig.RuntimeParams
	withoutJIT(params)
	if cfg.CDNPurge {
		params["merqa.cdn_purge"] = "on"
	} else {
		params["merqa.cdn_purge"] = "off"
	}
	for name, d := range map[string]time.Duration{
		"statement_timeout":                   cfg.StatementTimeout,
		"lock_timeout":                        cfg.LockTimeout,
		"idle_in_transaction_session_timeout": cfg.IdleInTransactionTimeout,
	} {
		if _, set := params[name]; !set && d > 0 {
			params[name] = strconv.FormatInt(d.Milliseconds(), 10)
		}
	}
	return poolConfig, nil
}

// withoutJIT turns PostgreSQL's JIT compiler off for a session unless the DSN chose a value.
// The store's statements run for milliseconds; a plan whose estimate passes jit_above_cost pays
// tens to hundreds of milliseconds of compilation first (0.9 s on every product save, R2-2).
func withoutJIT(params map[string]string) {
	if _, set := params["jit"]; !set {
		params["jit"] = "off"
	}
}

type sharedPoolKey struct{}
type sharedPool struct {
	role          string
	budget        int32
	mu            sync.Mutex
	web, jobs     *pgxpool.Pool
	total         int32
	dsn, identity string
}

// WithCorePool installs the composed web and worker budgets.
func WithCorePool(ctx context.Context) context.Context { return ForRole(ctx, "all") }

// ForRole reserves a store-wide budget even when web and worker run separately.
// Two slots remain for startup/cleanup connections and two for payments.
func ForRole(ctx context.Context, role string) context.Context {
	budget := int32(12)
	switch role {
	case "web":
		budget = 5
	case "worker":
		budget = 7
	}
	return context.WithValue(ctx, sharedPoolKey{}, &sharedPool{role: role, budget: budget})
}

// SplitWorker reports whether producers live in a separate web process.
func SplitWorker(ctx context.Context) bool {
	shared, _ := ctx.Value(sharedPoolKey{}).(*sharedPool)
	return shared == nil || shared.role == "worker"
}

func idlePool(cfg *pgxpool.Config) {
	// Without an AfterRelease hook pgx returns the connection synchronously.
	// Keep the capacity recent borrowers actually used until the idle timeout.
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	cfg.MaxConnIdleTime = 30 * time.Second
	cfg.HealthCheckPeriod = time.Second
}

func ConfigurePayments(cfg *pgxpool.Config, maxConns int32) error {
	if maxConns < 1 || maxConns > 2 {
		return errors.New("payments pool must have 1 or 2 connections")
	}
	cfg.MaxConns = maxConns
	withoutJIT(cfg.ConnConfig.RuntimeParams)
	idlePool(cfg)
	return nil
}

// ComposedJobsMax reserves room for a session lock and a second connection
// even on the smallest supported instance.
func (cfg PoolConfig) ComposedJobsMax() int32 {
	if !cfg.explicitMax {
		return 4
	}
	return max(2, min(4, cfg.MaxConns/3))
}

// OpenPool opens a pool and verifies the store identity before serving work.
func OpenPool(ctx context.Context, cfg PoolConfig) (*pgxpool.Pool, error) {
	shared, _ := ctx.Value(sharedPoolKey{}).(*sharedPool)
	if shared == nil {
		return openPool(ctx, cfg)
	}
	shared.mu.Lock()
	defer shared.mu.Unlock()
	total := shared.budget
	if cfg.explicitMax {
		total = cfg.MaxConns
	}
	if total > shared.budget {
		return nil, fmt.Errorf("POSTGRES_MAX_CONNS exceeds role connection budget of %d", shared.budget)
	}
	if shared.role == "all" && total < 4 {
		return nil, errors.New("POSTGRES_MAX_CONNS must be at least 4 for role all")
	}
	if shared.total != 0 && (shared.dsn != cfg.DSN || shared.identity != cfg.ExpectedStoreID || shared.total != total) {
		return nil, errors.New("composed services must use the same store database and connection budget")
	}
	slot := &shared.web
	statement := time.Minute
	cfg.MaxConns = total
	if shared.role == "worker" || (shared.role == "all" && cfg.Jobs) {
		slot = &shared.jobs
		statement = 12 * time.Minute
	}
	if shared.role == "all" {
		jobs := cfg.ComposedJobsMax()
		cfg.MaxConns = total - jobs
		if cfg.Jobs {
			cfg.MaxConns = jobs
		}
	}
	if *slot != nil {
		return *slot, nil
	}
	if !cfg.explicitStatement {
		cfg.StatementTimeout = statement
	}
	pool, err := openPool(ctx, cfg)
	if err != nil {
		return nil, err
	}
	shared.total, shared.dsn, shared.identity = total, cfg.DSN, cfg.ExpectedStoreID
	*slot = pool
	return pool, nil
}

func openPool(ctx context.Context, cfg PoolConfig) (*pgxpool.Pool, error) {
	poolConfig, err := cfg.pgx()
	if err != nil {
		return nil, err
	}
	fence.ConfigureCore(ctx, poolConfig)
	idlePool(poolConfig)
	if scheduler := wake.FromContext(ctx); scheduler != nil {
		metrics := enginemetrics.FromContext(ctx)
		poolConfig.BeforeConnect = func(ctx context.Context, c *pgx.ConnConfig) error {
			tracer := wake.NewCommitTracer(scheduler)
			if metrics != nil {
				tracer.OnSuccess = metrics.Success
			}
			wake.TraceWork(c, tracer, scheduler.NotifyWork)
			return nil
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("open postgres pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := storeidentity.Load(pingCtx, pool, cfg.ExpectedStoreID); err != nil {
		pool.Close()
		return nil, fmt.Errorf("check database identity: %w", err)
	}
	return pool, nil
}

// Raised matches explicit PL/pgSQL refusals without classifying unrelated
// database failures as client errors.
func Raised(err error, messages ...string) bool {
	var refusal *pgconn.PgError
	return errors.As(err, &refusal) && refusal.Code == "P0001" && slices.Contains(messages, refusal.Message)
}

// SessionTimeoutCode identifies PostgreSQL lock, idle-transaction and statement
// cancellations so callers can preserve retryable work and tenant health.
func SessionTimeoutCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "55P03", "25P03", "57014":
			return pgErr.Code
		}
	}
	return ""
}

// WithAdvisoryLock serializes work with transaction-level holders of the same
// bigint key. The backend stays outside a transaction between SQL statements.
// Never return a session with uncertain lock ownership to the pool.
func WithAdvisoryLock(ctx context.Context, pool *pgxpool.Pool, key int64, work func(*pgxpool.Conn) error) error {
	_, err := withSessionLock(ctx, pool, key, false, work)
	return err
}

// TryWithAdvisoryLock skips work when another session owns the key.
func TryWithAdvisoryLock(ctx context.Context, pool *pgxpool.Pool, key int64, work func(*pgxpool.Conn) error) (bool, error) {
	return withSessionLock(ctx, pool, key, true, work)
}

func withSessionLock(ctx context.Context, pool *pgxpool.Pool, key int64, try bool, work func(*pgxpool.Conn) error) (bool, error) {
	acquired := false
	err := pool.AcquireFunc(ctx, func(conn *pgxpool.Conn) (result error) {
		var err error
		if try {
			err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1::bigint)", key).Scan(&acquired)
		} else {
			_, err = conn.Exec(ctx, "SELECT pg_advisory_lock($1::bigint)", key)
			acquired = err == nil
		}
		if err != nil {
			_ = conn.Conn().Close(context.Background())
			return err
		}
		if !acquired {
			return nil
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			var unlocked bool
			err := conn.QueryRow(cleanup, "SELECT pg_advisory_unlock($1::bigint)", key).Scan(&unlocked)
			if err != nil || !unlocked {
				_ = conn.Conn().Close(cleanup)
				if err == nil {
					err = errors.New("postgres: advisory lock was not held")
				}
				result = errors.Join(result, err)
			}
		}()
		return work(conn)
	})
	return acquired, err
}
