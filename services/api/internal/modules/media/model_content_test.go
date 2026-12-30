package media

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/wake"
)

func TestDurableObjectCleanup(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db, Root: t.TempDir()}
	file := FileBlob{Body: []byte("document")}
	id, err := l.storeBlob(ctx, store, "file.pdf", "application/pdf", "first-key", file)
	if err != nil {
		t.Fatal(err)
	}
	generation := uuid.New()
	var key string
	if err = db.QueryRow(ctx, `DELETE FROM commerce.media_files WHERE id=$1 RETURNING storage_key`, id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(db)
	if err = l.reserve(ctx, q, key, uuid.Nil, nil, generation, "delete"); err != nil {
		t.Fatal(err)
	}
	lease := uuid.New()
	if work, err := q.NextMediaCleanup(ctx); err != nil || len(work) != 0 {
		t.Fatal("background cleaner raced the deleting request", work, err)
	}
	if _, err = q.ClaimMediaCleanup(ctx, sqlc.ClaimMediaCleanupParams{Generation: generation, Lease: lease, Manual: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = l.storeBlob(ctx, store, "file.pdf", "application/pdf", "second-key", file); err == nil {
		t.Fatal("rebound during unlink")
	}
	expire := func() {
		if _, err = db.Exec(ctx, `UPDATE commerce.media_cleanup SET lease_until=now()-interval '1 minute',retry_at=now()`); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	other := Library{DB: db, Root: t.TempDir()}
	if err = other.cleanup(ctx, store, generation, false); err == nil {
		t.Fatal("deleted with unrelated storage")
	}
	path := filepath.Join(l.Root, key[len("media/"):])
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	pending, err := q.ListMediaCleanupReviews(ctx, uuid.Nil)
	if err != nil || len(pending) != 1 || pending[0].ReviewReason != "storage_changed" {
		t.Fatal("missing manual review", pending, err)
	}
	if _, err = q.ClaimMediaCleanup(ctx, sqlc.ClaimMediaCleanupParams{Generation: generation, Lease: lease, Manual: true}); err == nil {
		t.Fatal("ordinary replay bypassed manual review")
	}
	if err = l.VerifyCleanupStorage(ctx, store, pending[0].StorageRevision, pending[0].Backend); err != nil {
		t.Fatal(err)
	}
	if n, err := q.RequeueMediaCleanup(ctx, sqlc.RequeueMediaCleanupParams{Generation: generation, Lease: pending[0].Lease}); err != nil || n != 1 {
		t.Fatal("retry", n, err)
	}
	if err = l.cleanup(ctx, store, generation, false); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err = l.storeBlob(ctx, store, "file.pdf", "application/pdf", "second-key", file); err != nil {
		t.Fatal(err)
	}
	if err = l.cleanup(ctx, store, generation, true); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal("old task removed new object", err)
	}
}

func TestCleanupRetryExhaustion(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db} // Missing local volume makes unlink fail.
	q := sqlc.New(db)
	generation := uuid.New()
	if err := l.reserve(ctx, q, "media/"+store.String()+"/file.pdf", uuid.Nil, nil, generation, "delete"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.media_cleanup SET attempts=9,retry_at=now() WHERE generation=$1`, generation); err != nil {
		t.Fatal(err)
	}
	if err := l.cleanup(ctx, store, generation, false); err == nil {
		t.Fatal("expected local storage failure")
	}
	pending, err := q.ListMediaCleanupReviews(ctx, uuid.Nil)
	if err != nil || len(pending) != 1 || pending[0].ReviewReason != "retry_exhausted" || pending[0].Attempts != 10 {
		t.Fatal(pending, err)
	}
	if work, err := q.NextMediaCleanup(ctx); err != nil || len(work) != 0 {
		t.Fatal("paused item returned to automatic processing", work, err)
	}
	if at, err := wake.DueTime(q.NextMediaCleanupDeadline(ctx)); err != nil || !at.IsZero() {
		t.Fatal("paused item armed the wake timer", at, err)
	}
}

func TestCleanupWakesAtPersistedDeadline(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db, Root: t.TempDir()}
	q := sqlc.New(db)
	generation := uuid.New()
	if err := l.reserve(t.Context(), q, "media/"+store.String()+"/file.pdf", uuid.Nil, nil, generation, "delete"); err != nil {
		t.Fatal(err)
	}
	var due time.Time
	if err := db.QueryRow(t.Context(), `UPDATE commerce.media_cleanup SET retry_at=now()+interval '100 milliseconds', lease_until=now()+interval '300 milliseconds'
		WHERE generation=$1 RETURNING lease_until`, generation).Scan(&due); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	timer := wake.New(0)
	if err := l.RegisterCleanup(timer, slog.New(slog.DiscardHandler)); err != nil {
		stop()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = timer.Run(wake.WorkerContext(ctx)) }()
	defer func() { stop(); <-done }()
	for {
		pending, err := q.PendingMediaCleanup(t.Context(), generation)
		if err != nil {
			t.Fatal(err)
		}
		if !pending {
			if time.Now().Before(due) {
				t.Fatal("cleanup ran before lease expiry")
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("cleanup missed the persisted lease deadline")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// The API pool, including a split Web process without a Jobs listener, delivers
// a local commit hint. Observe startup independently so it cannot satisfy the retry.
func TestLibraryCleanupWakesAfterOwnerRetry(t *testing.T) {
	for _, role := range []string{"all", "web", "standalone"} {
		t.Run(role, func(t *testing.T) {
			observer := pgtest.IsolatedPool(t)
			store := pgtest.Store(t, observer)
			timer := wake.New(0)
			base := wake.WithScheduler(t.Context(), timer)
			if role != "standalone" {
				base = platformdb.ForRole(base, role)
			}
			ctx, stop := context.WithTimeout(base, 5*time.Second)
			defer stop()
			writer, err := platformdb.OpenPool(ctx, platformdb.PoolConfig{DSN: observer.Config().ConnString()})
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			l := Library{DB: writer, Root: t.TempDir()}
			id := uuid.New()
			q := sqlc.New(observer)
			if err := l.reserve(ctx, q, "media/"+store.String()+"/item.pdf", uuid.Nil, nil, id, "delete"); err != nil {
				t.Fatal(err)
			}
			if n, err := q.RequireMediaCleanupReview(ctx, sqlc.RequireMediaCleanupReviewParams{Generation: id, Lease: id, Reason: "retry_exhausted"}); err != nil || n != 1 {
				t.Fatal("requesting review", n, err)
			}
			if err := l.RegisterCleanup(timer, slog.New(slog.DiscardHandler)); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { defer close(done); _ = timer.Run(wake.WorkerContext(ctx)) }()
			defer func() { stop(); <-done }()
			for {
				var started bool
				if err := observer.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()
				  AND state='idle' AND query LIKE '-- name: NextMediaCleanupDeadline%')`).Scan(&started); err != nil {
					t.Fatal(err)
				}
				if started {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := l.VerifyCleanupStorage(ctx, store, uuid.Nil, l.backend(nil)); err != nil {
				t.Fatal(err)
			}
			if n, err := sqlc.New(writer).RequeueMediaCleanup(ctx, sqlc.RequeueMediaCleanupParams{Generation: id, Lease: id}); err != nil || n != 1 {
				t.Fatal("requeue", n, err)
			}
			for {
				pending, err := q.PendingMediaCleanup(ctx, id)
				if err != nil {
					t.Fatal("cleanup missed the writer commit", err)
				}
				if !pending {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
