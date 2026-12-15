package storejobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"log/slog"
	"strings"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestLocalSweepBackoffRecoveryAndPanicIsolation(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	a := pgtest.Store(t, db)
	s := New(Deps{Queries: sqlc.New(db), Logger: slog.Default()})
	calls := map[uuid.UUID]int{}
	visit := func(ctx context.Context, id uuid.UUID) error {
		calls[id]++
		if id == a && calls[id] <= 3 {
			panic("unavailable")
		}
		return nil
	}
	for range 4 {
		s.SweepLocal(ctx, "local", time.Second, visit)
	}
	if calls[a] != 3 {
		t.Fatal(calls)
	}
	if _, err := db.Exec(ctx, `UPDATE store_job_status SET last_run_at=now()-interval '31 seconds' WHERE job='local'`); err != nil {
		t.Fatal(err)
	}
	s.SweepLocal(ctx, "local", time.Second, visit)
	var failures int
	if err := db.QueryRow(ctx, `SELECT consecutive_failures FROM store_job_status WHERE job='local'`).Scan(&failures); err != nil || failures != 0 || calls[a] != 4 {
		t.Fatal(calls, failures, err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	s.SweepLocalStores(cancelCtx, "local", time.Second, []uuid.UUID{a}, visit)
	if calls[a] != 4 {
		t.Fatal("cancelled visit ran")
	}
}
func TestDatabaseTimeoutPreservesStoreStatus(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	var logs bytes.Buffer
	s := New(Deps{Queries: sqlc.New(db), Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	ctx := context.Background()
	s.record(ctx, store, "local", errors.New("original store failure"), visitObservation{})
	for _, code := range []string{"55P03", "25P03", "57014"} {
		s.record(ctx, store, "local", fmt.Errorf("database: %w", &pgconn.PgError{Code: code}), visitObservation{slow: true})
		var failures int
		var last string
		if err := db.QueryRow(ctx, `SELECT consecutive_failures,last_error FROM store_job_status WHERE job=$1`, "local").Scan(&failures, &last); err != nil || failures != 1 || last != "original store failure" || !strings.Contains(logs.String(), code) {
			t.Errorf("%s: failures=%d last=%q err=%v logs=%s", code, failures, last, err, &logs)
		}
	}
}
