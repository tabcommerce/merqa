package fence

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
)

func TestDualStartOnlyOneWorkerCommits(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	a, b := New(db, time.Minute), New(db, time.Minute)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, l := range []*Lease{a, b} {
		go func() { <-start; results <- l.Acquire(t.Context()) }()
	}
	close(start)
	x, y := <-results, <-results
	if !((x == nil && errors.Is(y, ErrLost)) || (y == nil && errors.Is(x, ErrLost))) {
		t.Fatalf("leases %v, %v", x, y)
	}
}
func TestTakeoverFencesStaleInstance(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	a, b := New(db, time.Minute), New(db, time.Minute)
	if err := a.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET expires_at=now()-interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	if err := b.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	for _, l := range []*Lease{a, b} {
		err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return l.Check(context.Background(), tx) })
		if l == a && !errors.Is(err, ErrLost) || l == b && err != nil {
			t.Fatalf("check: %v", err)
		}
	}
	if err := a.Acquire(ctx); !errors.Is(err, ErrLost) {
		t.Fatalf("stale lease reacquired: %v", err)
	}
}

func TestAllAcquiresBothSlotsAtomically(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	if err := ForRole(db, time.Minute, "worker").Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ForRole(db, time.Minute, "all").Acquire(ctx); !errors.Is(err, ErrLost) {
		t.Fatalf("expected worker conflict: %v", err)
	}
	if err := ForRole(db, time.Minute, "web").Acquire(ctx); err != nil {
		t.Fatalf("failed all left a partial web lease: %v", err)
	}
}

func TestRoleSlotsAndTakeoverRollBackOpenWrites(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	web, worker := ForRole(db, time.Minute, "web"), ForRole(db, time.Minute, "worker")
	if err := web.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ForRole(db, time.Minute, "all").Acquire(ctx); !errors.Is(err, ErrLost) {
		t.Fatalf("all acquired occupied slots: %v", err)
	}
	// The production signaling role can retire ordinary application logins.
	// PostgreSQL reserves termination of a superuser backend for superusers.
	role := "fence_worker_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	password := uuid.NewString()
	if _, err := db.Exec(ctx, "CREATE ROLE "+role+" LOGIN PASSWORD '"+password+"'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), "DROP OWNED BY "+role+"; DROP ROLE "+role); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.Exec(ctx, "GRANT SELECT(holder,fence) ON public.runtime_lease TO "+role+
		"; GRANT USAGE ON SCHEMA commerce TO "+role+
		"; GRANT INSERT ON commerce.products TO "+role+
		"; GRANT SELECT, INSERT, UPDATE(kind) ON public.river_job TO "+role+
		"; GRANT USAGE ON SEQUENCE public.river_job_id_seq TO "+role); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	cfg.ConnConfig.User, cfg.ConnConfig.Password = role, password
	Attach(cfg, worker.Slots(), func(error) {})
	old, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	app, err := old.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Rollback(ctx)
	if _, err = app.Exec(ctx, "insert into commerce.products(title,slug,status,product_kind) values('fenced','fenced','active','simple')"); err != nil {
		t.Fatal(err)
	}
	q, err := riverqueue.New(old, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	job, err := old.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer job.Rollback(ctx)
	if _, err = q.InsertTx(ctx, job, riverqueue.PeriodicArgs{Name: "fenced"}, riverqueue.PeriodicOptions()); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "update public.runtime_lease set expires_at=now() where slot='worker'"); err != nil {
		t.Fatal(err)
	}
	successor := ForRole(db, time.Minute, "worker")
	if err := successor.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if app.Commit(ctx) == nil || job.Commit(ctx) == nil {
		t.Fatal("superseded connection committed")
	}
	if err := old.Ping(ctx); !errors.Is(err, ErrLost) {
		t.Fatalf("stale reconnect: %v", err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.products WHERE slug='fenced')+(SELECT count(*) FROM river_job WHERE args->>'name'='fenced')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("stale rows=%d: %v", count, err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := successor.Check(ctx, tx); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "insert into commerce.products(title,slug,status,product_kind) values('fresh','fresh','active','simple')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := web.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
}

// An old login can arrive after the retirement scan and before COMMIT. It
// waits at admission and validates against a snapshot taken after publication.
func TestLoginWaitsForEpochPublication(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	old := New(db, time.Minute)
	if err := old.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	handoff, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer handoff.Rollback(ctx)
	if _, err := handoff.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock($1)", admissionLock); err != nil {
		t.Fatal(err)
	}
	if _, err := handoff.Exec(ctx, "UPDATE public.runtime_lease SET fence=fence+1 WHERE slot='worker'"); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	Attach(cfg, old.Slots(), func(error) {})
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	result := make(chan error, 1)
	go func() { result <- pool.Ping(ctx) }()
	for {
		var waiting bool
		err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database()
 AND application_name=$1 AND wait_event='advisory')`, cfg.ConnConfig.RuntimeParams["application_name"]).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case e := <-result:
			t.Fatalf("admitted before epoch publication: %v", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := handoff.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrLost) {
		t.Fatalf("old epoch after publication: %v", err)
	}
}

func TestRenewalReportsSupersededSlot(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	all := ForRole(db, time.Minute, "all")
	if err := all.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	slots := all.Slots()
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET expires_at=now() WHERE slot='worker'"); err != nil {
		t.Fatal(err)
	}
	if err := New(db, time.Minute).Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	all.renewAt = time.Time{}
	// Both the detecting checkout and subsequent checkouts retain the worker epoch.
	for range 2 {
		err := all.RenewOn(ctx, conn.Conn())
		var lost *LostError
		if !errors.As(err, &lost) || lost.Slot != "worker" || lost.Epoch != slots[1].Epoch {
			t.Fatalf("renewal returned %v, want superseded worker epoch %d", err, slots[1].Epoch)
		}
	}
}

func TestReleaseReportsTakenSlot(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	all := ForRole(db, time.Minute, "all")
	if err := all.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	slots := all.Slots()
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET expires_at=now() WHERE slot='worker'"); err != nil {
		t.Fatal(err)
	}
	next := New(db, time.Minute)
	if err := next.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	// A disconnected worker can reach shutdown without another checkout or renewal.
	err := all.Release(ctx, db)
	var lost *LostError
	if !errors.As(err, &lost) || lost.Slot != "worker" || lost.Epoch != slots[1].Epoch {
		t.Fatalf("release returned %v, want superseded worker epoch %d", err, slots[1].Epoch)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(CASE slot
		WHEN 'web' THEN expires_at='-infinity'
		WHEN 'worker' THEN holder=$1 AND expires_at>now() END)
		FROM runtime_lease`, next.Slots()[0].Holder).Scan(&ok); err != nil || !ok {
		t.Fatalf("release should expire only the retained web slot: %v, %v", ok, err)
	}
	if err := next.Release(ctx, db); err != nil {
		t.Fatal(err)
	}
}
