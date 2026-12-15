package fence

import (
	"context"
	"errors"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
)

func TestIdleProbeDistinguishesContendedFromLost(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	lease := ForRole(db, time.Minute, "web")
	if err := lease.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	probe := IdleProbe(WithLease(run, lease, stop))
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", admissionLock); err != nil {
		t.Fatal(err)
	}
	if err := probe(ctx); err == nil || errors.Is(err, ErrLost) || run.Err() != nil {
		t.Fatalf("contended takeover: probe %v, runtime %v", err, context.Cause(run))
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := probe(ctx); err != nil {
		t.Fatalf("aborted takeover must allow readiness again: %v", err)
	}
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET holder='other' WHERE slot='web'"); err != nil {
		t.Fatal(err)
	}
	if err := probe(ctx); !errors.Is(err, ErrLost) || !errors.Is(context.Cause(run), ErrLost) {
		t.Fatalf("lost holder: probe %v, runtime %v", err, context.Cause(run))
	}
}
