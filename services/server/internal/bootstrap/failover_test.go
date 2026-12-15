package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/pgtest"
)

type standbyLog chan struct{}

func (l standbyLog) Write(b []byte) (int, error) {
	select {
	case l <- struct{}{}:
	default:
	}
	return len(b), nil
}

type standbySQL struct{ count atomic.Int64 }

func (s *standbySQL) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	s.count.Add(1)
	return ctx
}
func (*standbySQL) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestStandbyGracefulRelease(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	owner := fence.New(db, time.Minute)
	if err := owner.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LISTEN_ADDR", "127.0.0.1:0")
	notice := make(standbyLog, 1)
	var sql standbySQL
	cfg := db.Config()
	cfg.ConnConfig.Tracer = &sql
	cfg.MaxConns = 1
	backup, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	result := make(chan error, 1)
	go func() {
		result <- acquireOrWait(ctx, backup, fence.New(backup, time.Minute), "worker", slog.New(slog.NewTextHandler(notice, nil)))
	}()
	select {
	case <-notice:
	case err := <-result:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	before := sql.count.Load()
	select {
	case err := <-result:
		t.Fatalf("unexpected takeover: %v", err)
	case <-time.After(5 * time.Second):
	}
	if n := sql.count.Load() - before; n != 0 {
		t.Fatalf("%d idle SQL statements", n)
	}
	start := time.Now()
	if err := owner.Release(ctx, db); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("takeover exceeded five seconds")
	}
	t.Logf("graceful release to takeover: %v", time.Since(start))
}

func TestWriteDeadlineUnknownCommit(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, "CREATE TABLE test_write_command (id text PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	// Send COMMIT and a delayed confirmation in one protocol message. PostgreSQL
	// commits the row, while pgx is still waiting for the end of the command.
	h := writeDeadline(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		conn, err := db.Acquire(ctx)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer conn.Release()
		tx, err := conn.Begin(ctx)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer tx.Rollback(ctx)
		tag, err := tx.Exec(ctx, "INSERT INTO test_write_command VALUES ($1) ON CONFLICT DO NOTHING", r.Header.Get("Idempotency-Key"))
		if err == nil && tag.RowsAffected() == 1 {
			_, err = conn.Conn().PgConn().Exec(ctx, "COMMIT; SELECT pg_sleep(2)").ReadAll()
		} else if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			http.Error(w, "commit failed", 500)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}), 250*time.Millisecond)
	send := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/orders", nil)
		r.Header.Set("Idempotency-Key", "k")
		h.ServeHTTP(w, r)
		return w
	}
	w := send()
	if w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("timeout: %d %v", w.Code, w.Header())
	}
	if w = send(); w.Code != 201 {
		t.Fatalf("retry: %d", w.Code)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM test_write_command").Scan(&count); err != nil || count != 1 {
		t.Fatalf("rows=%d err=%v", count, err)
	}
}

// A holder that was killed cannot release its lease. Its successor on the same
// machine recognises the exit and does not wait the lease out; while the
// holder lives, the successor stays quiet.
func TestStandbyTakesOverFromExitedHolder(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	if !fence.WitnessSupported(dir) {
		t.Skipf("%s is not on a local file system", dir)
	}
	owner := fence.New(db, time.Hour)
	if err := owner.Witness(dir); err != nil {
		t.Fatal(err)
	}
	if err := owner.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LISTEN_ADDR", "127.0.0.1:0")
	notice := make(standbyLog, 1)
	var sql standbySQL
	cfg := db.Config()
	cfg.ConnConfig.Tracer = &sql
	cfg.MaxConns = 1
	backup, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	next := fence.New(backup, time.Hour)
	if err := next.Witness(dir); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		result <- acquireOrWait(ctx, backup, next, "worker", slog.New(slog.NewTextHandler(notice, nil)))
	}()
	select {
	case <-notice:
	case err := <-result:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	before := sql.count.Load()
	select {
	case err := <-result:
		t.Fatalf("live holder displaced: %v", err)
	case <-time.After(3 * exitWatchInterval):
	}
	if n := sql.count.Load() - before; n != 0 {
		t.Fatalf("%d SQL statements while watching a live holder", n)
	}
	// The kernel closes a killed process's files.
	start := time.Now()
	for _, f := range owner.WitnessFiles() {
		_ = f.Close()
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("takeover from an exited holder exceeded five seconds")
	}
	t.Logf("holder exit to takeover: %v", time.Since(start))
	var holder string
	var epoch int64
	if err := db.QueryRow(ctx, "SELECT holder,fence FROM runtime_lease WHERE slot='worker'").Scan(&holder, &epoch); err != nil || holder != next.Slots()[0].Holder || epoch != 2 {
		t.Fatalf("holder=%s epoch=%d err=%v", holder, epoch, err)
	}
	if err := owner.Acquire(ctx); !errors.Is(err, fence.ErrLost) {
		t.Fatalf("exited holder reacquired: %v", err)
	}
}
