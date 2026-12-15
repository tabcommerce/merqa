package storeexit

import (
	"log/slog"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestExitWaitsForOutstandingWithdrawalAndCompletesOnce(t *testing.T) {
	ctx, db := t.Context(), pgtest.IsolatedPool(t)
	id := pgtest.Store(t, db)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO domains(host,kind) VALUES ('exit.example', 'platform')`)
	exec(`UPDATE stores SET edge_paused=true`)
	exec(`INSERT INTO store_exit DEFAULT VALUES`)
	s := Service{DB: db, RequireEdge: true}
	if err := s.Run(ctx, id); err != errWaitingForEdge {
		t.Fatalf("expected pending withdrawal, got %v", err)
	}
	exec(`UPDATE edge_cache_state SET purged_generation=generation,followup_at=NULL`)
	for range 2 {
		if err := s.Run(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM store_exit e JOIN audit_events a ON true WHERE phase='disconnected' AND last_error='' AND a.action='store.disconnected' AND a.outcome='succeeded'`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestSweepCompletesPendingExitOnce(t *testing.T) {
	db, ctx := pgtest.IsolatedPool(t), t.Context()
	{
		pgtest.Store(t, db)
		if _, err := db.Exec(ctx, `INSERT INTO store_exit(requested_at) VALUES ($1)`, time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	s := Service{DB: db, Logger: slog.Default(), Concurrency: 1}
	s.Sweep(ctx)
	s.Sweep(ctx)
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM store_exit e JOIN store_job_status s ON true WHERE e.phase='disconnected' AND s.job='store_exit' AND s.consecutive_failures=0`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
