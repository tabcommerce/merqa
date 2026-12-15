package platformdb

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

func TestPoolsRespectStoreCap(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := WithCorePool(context.Background())
	cfg := PoolConfig{DSN: db.Config().ConnString(), MaxConns: 5}
	a, err := OpenPool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenPool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	payment, _ := pgxpool.ParseConfig(cfg.DSN)
	if err := ConfigurePayments(payment, 2); err != nil {
		t.Fatal(err)
	}
	if a != b || a.Config().MaxConns+payment.MaxConns+2 > 16 || a.Config().MinConns != 0 || payment.MinConns != 0 || a.Config().MaxConnIdleTime != 30*time.Second {
		t.Fatal("unbounded or unshared pools")
	}
	split := int32(0)
	for _, role := range []string{"web", "worker"} {
		pool, err := OpenPool(ForRole(t.Context(), role), cfg)
		if err != nil {
			t.Fatal(err)
		}
		split += pool.Config().MaxConns
		pool.Close()
	}
	if split+payment.MaxConns+2 > 16 {
		t.Fatalf("split topology exceeds store cap: %d core slots", split)
	}
	if ConfigurePayments(payment, 3) == nil {
		t.Fatal("payment override exceeds budget")
	}
}

func TestRecentBurstReusesBothConnections(t *testing.T) {
	seed := pgtest.IsolatedPool(t)
	pgtest.Store(t, seed)
	ctx := t.Context()
	pool, err := OpenPool(ctx, PoolConfig{DSN: seed.Config().ConnString(), MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for range 20 {
		a, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		b, err := pool.Acquire(ctx)
		a.Release()
		if err != nil {
			t.Fatal(err)
		}
		b.Release()
	}
	if n := pool.Stat().NewConnsCount(); n != 2 {
		t.Fatalf("opened %d sessions for repeated pairs, want 2", n)
	}
}

func TestComposedWebSurvivesJobsSaturation(t *testing.T) {
	seed := pgtest.IsolatedPool(t)
	pgtest.Store(t, seed)
	ctx := ForRole(t.Context(), "all")
	cfg := PoolConfig{DSN: seed.Config().ConnString(), MaxConns: 4, explicitMax: true, StatementTimeout: time.Minute}
	web, err := OpenPool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	cfg.Jobs = true
	cfg.StatementTimeout = 12 * time.Minute
	jobs, err := OpenPool(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	for range jobs.Config().MaxConns {
		conn, err := jobs.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
	}
	queryCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if _, err := web.Exec(queryCtx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
}

func TestComposedPoolBudgets(t *testing.T) {
	seed := pgtest.IsolatedPool(t)
	pgtest.Store(t, seed)
	for total, jobsMax := range map[int32]int32{0: 4, 3: 0, 4: 2, 6: 2, 8: 2, 9: 3, 11: 3, 12: 4, 13: 0} {
		ctx := ForRole(t.Context(), "all")
		cfg := PoolConfig{DSN: seed.Config().ConnString(), MaxConns: total, explicitMax: total != 0, Jobs: true}
		jobs, err := OpenPool(ctx, cfg)
		if jobsMax == 0 {
			if err == nil {
				jobs.Close()
				t.Fatalf("accepted total %d", total)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		cfg.Jobs = false
		cfg.StatementTimeout = 15 * time.Second
		web, err := OpenPool(ctx, cfg)
		if err != nil {
			jobs.Close()
			t.Fatal(err)
		}
		jobs.Close()
		web.Close()
		if total == 0 {
			total = 12
		}
		if jobs.Config().MaxConns != jobsMax || web.Config().MaxConns != total-jobsMax {
			t.Fatalf("total %d: jobs %d, web %d", total, jobs.Config().MaxConns, web.Config().MaxConns)
		}
	}
}

func TestComposedSessionTimeoutsWakeAndIdle(t *testing.T) {
	seed := pgtest.IsolatedPool(t)
	pgtest.Store(t, seed)
	timer := wake.New(0)
	ctx, cancel := context.WithCancel(ForRole(wake.WithScheduler(t.Context(), timer), "all"))
	defer cancel()
	open := func(jobs bool, seconds int) *pgxpool.Pool {
		t.Helper()
		pool, err := OpenPool(ctx, PoolConfig{DSN: seed.Config().ConnString(), Jobs: jobs})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		var got int
		if err := pool.QueryRow(ctx, "SELECT extract(epoch FROM current_setting('statement_timeout')::interval)::int").Scan(&got); err != nil || got != seconds {
			t.Fatalf("jobs=%t: statement timeout %ds, want %ds: %v", jobs, got, seconds, err)
		}
		return pool
	}
	web, jobs := open(false, 60), open(true, 720)
	turn := make(chan struct{}, 2)
	if err := wake.FromContext(ctx).RegisterWork("test", func(context.Context) (time.Time, error) {
		turn <- struct{}{}
		return time.Time{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	go timer.Run(ctx)
	wait := func() {
		t.Helper()
		select {
		case <-turn:
		case <-time.After(3 * time.Second):
			t.Fatal("worker did not wake")
		}
	}
	wait()
	if _, err := web.Exec(ctx, "CREATE TEMP TABLE wake_probe (n int); INSERT INTO wake_probe VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	wait()
	cancel()
	deadline := time.Now().Add(36 * time.Second)
	for web.Stat().TotalConns()+jobs.Stat().TotalConns() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("idle sessions: web %d, jobs %d", web.Stat().TotalConns(), jobs.Stat().TotalConns())
		}
		time.Sleep(250 * time.Millisecond)
	}
}
