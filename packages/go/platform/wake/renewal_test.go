package wake

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/pgtest"
)

// An idle Compose readiness check borrows a connection after the lease's
// renewal deadline. The renewal must not look like a merchant edit.
func TestReadinessRenewsLeaseWithoutWakingStore(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	lease := fence.ForRole(db, time.Microsecond, "all")
	if err := lease.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE runtime_lease SET expires_at='-infinity'"); err != nil {
		t.Fatal(err)
	}

	s := New(0)
	if err := s.Register("maintenance", func(context.Context) (time.Time, error) {
		return time.Time{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	cfg.MaxConns = 1
	fence.ConfigureCore(fence.WithLease(ctx, lease, func(err error) { t.Error(err) }), cfg)
	cfg.ConnConfig.Tracer = NewCommitTracer(s)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	revision := StoreRevision()
	if err := pool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	var renewed int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM runtime_lease WHERE isfinite(expires_at)").Scan(&renewed); err != nil || renewed != 2 {
		t.Fatalf("renewed %d slots, want both: %v", renewed, err)
	}
	// Notifications are queued synchronously even before the scheduler starts.
	signal := s.tasks["maintenance"].signal
	if len(signal) != 0 || StoreRevision() != revision {
		t.Fatalf("lease renewal queued %d wakeups and advanced the store revision by %d", len(signal), StoreRevision()-revision)
	}
	if _, err := pool.Exec(ctx, "CREATE TEMP TABLE edits (n int); INSERT INTO edits VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if len(signal) != 1 || StoreRevision() != revision+1 {
		t.Fatal("the next business commit must wake the store and invalidate cached reads exactly once")
	}
}
