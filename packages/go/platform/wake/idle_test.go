package wake_test

import (
	"context"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

// Use the production pool settings against real backends. Observation uses a
// separate connection. The full five-process 30-minute benchmark also measures
// service SQL and RSS after placing orders through the admin host.
func TestIdleStoreReleasesAllBackends(t *testing.T) {
	observer := pgtest.Pool(t)
	var databases []string
	tag := "quiescence-" + uuid.NewString()
	for range 5 {
		seed := pgtest.IsolatedPool(t)
		pgtest.Store(t, seed)
		cfg := seed.Config()
		u, err := url.Parse(cfg.ConnConfig.ConnString())
		if err != nil {
			t.Fatal(err)
		}
		params := u.Query()
		params.Set("application_name", tag)
		u.RawQuery = params.Encode()
		dsn := u.String()
		pool, err := platformdb.OpenPool(platformdb.WithCorePool(t.Context()), platformdb.PoolConfig{DSN: dsn})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		var name string
		err = pool.QueryRow(t.Context(), "SELECT current_database()").Scan(&name)
		if err != nil {
			t.Fatal(err)
		}
		databases = append(databases, name)
	}
	count := func() int {
		var n int
		if err := observer.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname=ANY($1) AND application_name=$2", databases, tag).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 5 {
		t.Fatalf("warmed %d backends, want five", n)
	}
	deadline := time.Now().Add(34 * time.Second)
	for n := count(); n != 0; n = count() {
		if time.Now().After(deadline) {
			t.Fatalf("%d idle backends retained", n)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// A safety sweep with an empty result owns a single callback for its boundary.
// Record every invocation over a half-hour with the real timer implementation.
func TestIdleStoreIssuesOnlySafetySweeps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for range 5 {
			s := wake.New(0)
			var scans atomic.Int32
			if err := s.Register("durable deadlines", func(context.Context) (time.Time, error) { scans.Add(1); return time.Time{}, nil }); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			go s.Run(ctx)
			synctest.Wait()
			time.Sleep(wake.SafetyInterval - time.Second)
			if n := scans.Load(); n != 1 {
				t.Fatalf("unexpected reads before safety sweep: %d", n)
			}
			time.Sleep(wake.SafetyInterval + 2*time.Second)
			if n := scans.Load(); n != 3 {
				t.Fatalf("got %d scans, want startup and two sweeps", n)
			}
			cancel()
		}
	})
}

type queryCounter struct{ n atomic.Int32 }

func (c *queryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (*queryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Compress each 15-minute safety interval to 200ms. Count every statement
// on the listener and on the scheduled reader through both safety scans.
func TestIdleWorkListenerAddsNoSQLInTwoSafetyIntervals(t *testing.T) {
	cfg := pgtest.IsolatedPool(t).Config()
	cfg.MaxConns = 1
	counter := new(queryCounter)
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const interval = 200 * time.Millisecond
	timer := wake.New(interval)
	var scans atomic.Int32
	third := make(chan time.Time, 1)
	ready := make(chan struct{})
	stopped := make(chan error, 1)
	go func() { stopped <- wake.ListenWork(ctx, pool, timer.NotifyWork, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-stopped:
		t.Fatal(err)
	}
	defer func() { cancel(); <-stopped }()
	baseline := counter.n.Load()
	// The LISTEN catch-up is satisfied by the initial durable scan.
	// Register on a fresh scheduler after subscribing to avoid counting the
	// startup signal as part of the idle window.
	if err := timer.RegisterWork("store_jobs", func(ctx context.Context) (time.Time, error) {
		_, err := pool.Exec(ctx, "SELECT 1")
		if scans.Add(1) == 3 {
			third <- time.Now()
		}
		return time.Time{}, err
	}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- timer.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case at := <-third:
		if at.Sub(start) < interval*18/10 {
			t.Fatalf("unexpected wake during idle window: %v", at.Sub(start))
		}
	case <-time.After(3 * interval):
		t.Fatal("missing safety scan")
	}
	if got := counter.n.Load() - baseline; got != 3 {
		t.Fatalf("idle SQL count = %d, want initial read and two safety reads", got)
	}
}
