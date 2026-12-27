package media

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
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
	if _, err = q.ClaimMediaCleanup(ctx, sqlc.ClaimMediaCleanupParams{Generation: generation, Lease: lease}); err != nil {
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
	if _, err := db.Exec(ctx, `UPDATE commerce.media_cleanup SET attempts=9 WHERE generation=$1`, generation); err != nil {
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
}
