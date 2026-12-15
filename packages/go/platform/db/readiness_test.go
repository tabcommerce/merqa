package platformdb

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/pgtest"
)

func readinessPools(t *testing.T, idle bool) (context.Context, *pgxpool.Pool, *pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	lease := fence.ForRole(db, time.Microsecond, "all")
	if err := lease.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	lifetime, stop := context.WithCancelCause(ctx)
	t.Cleanup(func() { stop(nil) })
	run := WithCorePool(fence.WithLease(lifetime, lease, stop))
	open := func(jobs bool) *pgxpool.Pool {
		pool, err := OpenPool(run, PoolConfig{DSN: db.Config().ConnString(), Jobs: jobs})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	web, jobs := open(false), open(true)
	// AcquireAllIdle itself runs PrepareConn, so expire both slots only after draining.
	if idle {
		drainIdle(t, web)
	}
	drainIdle(t, jobs)
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET expires_at='-infinity'"); err != nil {
		t.Fatal(err)
	}
	return run, db, web, jobs
}

func drainIdle(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := t.Context()
	for _, c := range pool.AcquireAllIdle(ctx) {
		if err := c.Hijack().Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIdleReadinessLeavesBothPoolsEmpty(t *testing.T) {
	ctx := t.Context()
	run, db, web, jobs := readinessPools(t, true)
	ready := Readiness(run)
	for range 2 {
		if err := ready(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if w, j := web.Stat().TotalConns(), jobs.Stat().TotalConns(); w != 0 || j != 0 {
		t.Fatalf("idle checks repopulated runtime pools: web=%d jobs=%d", w, j)
	}
	var renewed int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM runtime_lease WHERE isfinite(expires_at)").Scan(&renewed); err != nil || renewed != 0 {
		t.Fatalf("idle probe renewed %d slots: %v", renewed, err)
	}
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET fence=fence+1 WHERE slot='worker'"); err != nil {
		t.Fatal(err)
	}
	var lost *fence.LostError
	if err := ready(ctx); !errors.As(err, &lost) || lost.Slot != "worker" || !errors.Is(context.Cause(run), fence.ErrLost) {
		t.Fatalf("worker takeover not propagated: %v, cause %v", err, context.Cause(run))
	}
}

func TestActiveReadinessChecksWarmPoolAndRenews(t *testing.T) {
	ctx := t.Context()
	run, db, web, jobs := readinessPools(t, false)
	before := web.Stat().AcquireCount()
	if err := Readiness(run)(ctx); err != nil {
		t.Fatal(err)
	}
	if web.Stat().AcquireCount() <= before || jobs.Stat().TotalConns() != 0 {
		t.Fatal("readiness must check the active pool without opening the other pool")
	}
	var renewed int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM runtime_lease WHERE isfinite(expires_at)").Scan(&renewed); err != nil || renewed != 2 {
		t.Fatalf("runtime checkout renewed %d slots: %v", renewed, err)
	}
}

func TestReadinessDuringJobsSweepKeepsWebCold(t *testing.T) {
	ctx := t.Context()
	run, _, web, jobs := readinessPools(t, true)
	if err := jobs.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	before := jobs.Stat().AcquireCount()
	ready := Readiness(run)
	if err := ready(ctx); err != nil {
		t.Fatal(err)
	}
	if web.Stat().TotalConns() != 0 || jobs.Stat().AcquireCount() <= before {
		t.Fatal("the safety sweep should not cause readiness to open the web pool")
	}
	if err := web.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	w, j := web.Stat().AcquireCount(), jobs.Stat().AcquireCount()
	if err := ready(ctx); err != nil {
		t.Fatal(err)
	}
	if web.Stat().AcquireCount() <= w || jobs.Stat().AcquireCount() <= j {
		t.Fatal("both active pools must be checked")
	}
}

func TestReadinessRequiresAllConfiguredPools(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	run := WithCorePool(ctx)
	web, err := OpenPool(run, PoolConfig{DSN: db.Config().ConnString()})
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	if err := Readiness(run)(ctx); err == nil {
		t.Fatal("role all reported ready before Jobs registered its pool")
	}
}
