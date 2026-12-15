package fence

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
)

func heldBy(t *testing.T, err error) *HeldError {
	t.Helper()
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("expected an occupied lease, got %v", err)
	}
	return held
}

// A database copied at a point in time carries the leases of the process that was serving then.
// Nobody runs on the copy, yet its successor would wait the leases out.
func restoredLease(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	if _, err := db.Exec(t.Context(), `INSERT INTO runtime_lease(slot,holder,fence,expires_at)
 VALUES('web','0b0e4d2e-4a53-4b8f-9b0a-2f6d1c1e7a01',7,clock_timestamp()+interval '2 minutes'),
       ('worker','0b0e4d2e-4a53-4b8f-9b0a-2f6d1c1e7a02',4,clock_timestamp()+interval '2 minutes')`); err != nil {
		t.Fatal(err)
	}
}

func TestRestoredLeaseWithoutWitnessStaysHeld(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	restoredLease(t, db)
	next := ForRole(db, time.Minute, "all")
	heldBy(t, next.Acquire(ctx))

	var unproven *UnprovenError
	if out, err := ReleaseStopped(ctx, db, ""); !errors.As(err, &unproven) || out != nil || unproven.Slot != "web" || unproven.Epoch != 7 ||
		unproven.Remaining < time.Minute || unproven.Remaining > 2*time.Minute {
		t.Fatalf("unproven release: %+v, %v", out, err)
	}
	heldBy(t, next.Acquire(ctx))
}

func TestReleaseRefusesWhileRuntimeSessionsAreConnected(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	running := ForRole(db, time.Minute, "worker")
	if err := running.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config().Copy()
	Attach(cfg, running.Slots(), func(error) {})
	sessions, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer sessions.Close()
	if err := sessions.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if out, err := ReleaseStopped(ctx, db, ""); !errors.Is(err, ErrRunning) || out != nil {
		t.Fatalf("release under a running instance: %+v, %v", out, err)
	}
	// The running instance kept its lease.
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return running.Check(ctx, tx) }); err != nil {
		t.Fatal(err)
	}
}
