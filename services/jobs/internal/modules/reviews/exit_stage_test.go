package reviews

import (
	"bytes"
	"context"
	"encoding/json"
	"io"

	"os"
	"path/filepath"
	"strings"

	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/pgtest"
)

func TestExitSnapshotFreezesSubmittedReviewsAndPrivateReadyMedia(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store, source := pgtest.Store(t, db), uuid.New()
	var root, draft int64
	if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,body,rating,author,status) VALUES ($1, 1, '=shopper', 5, 'buyer', 'approved') RETURNING id`, source).Scan(&root); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.review_records(source_id,product_id,body,rating,author,purchase_binding,draft_expires_at) VALUES ($1, 1, '', 0, '', 'DRAFT_SECRET', now()) RETURNING id`, source).Scan(&draft); err != nil {
		t.Fatal(err)
	}
	nativeExec(t, db, `INSERT INTO commerce.review_records(source_id,product_id,body,rating,author) SELECT $1, 1, 'unapproved-'||n, 3, 'buyer' FROM generate_series(1,257) n`, source)
	peer := pgtest.FreshDB(t)
	pgtest.Store(t, peer)
	nativeExec(t, peer, `INSERT INTO commerce.review_records(source_id,product_id,body,rating,author) VALUES ($1, 1, 'FOREIGN', 5, 'buyer')`, uuid.New())
	for _, rid := range []int64{root, draft} {
		nativeExec(t, db, `INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256) VALUES ($1, $2, gen_random_uuid(), gen_random_uuid(), 'image/png', 30, sha256('staging'), now(), now()+interval '1 minute', 'ready', 10, sha256('cleanbytes'))`, source, rid)
	}
	nativeExec(t, db, `INSERT INTO commerce.review_moderation_receipts(source_id,review_id,operation_key,fingerprint,result) VALUES ($1, $2, 'approve-root', sha256('approve'), '{}')`, source, root)
	nativeExec(t, db, `UPDATE commerce.review_media_uploads SET approved_version=1 WHERE review_id=$1`, root)
	visible := func(want bool) {
		t.Helper()
		var got bool
		err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.review_public_media WHERE review_id=$1)`, root).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("current media visibility: %t, %v", got, err)
		}
	}
	visible(true)
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Acquire H's snapshot before an independent writer withdraws approval and erases bytes/rows.
	if _, err = tx.Exec(ctx, `select pg_current_snapshot()`); err != nil {
		t.Fatal(err)
	}
	nativeExec(t, db, `UPDATE commerce.review_records SET status='spam',version=2 WHERE id=$1`, root)
	visible(false) // Frozen private bytes cannot keep the public download alive.
	nativeExec(t, db, `DELETE FROM commerce.review_media_uploads`)
	nativeExec(t, db, `DELETE FROM commerce.review_records WHERE id=$1`, root)
	dir := t.TempDir()
	n, err := StageExit(ctx, tx, store, dir)
	if err != nil || n != 260 {
		t.Fatalf("count %d: %v", n, err)
	}
	read := func(file string) []byte {
		b, e := os.ReadFile(filepath.Join(dir, file))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	b := read("reviews.json")
	var data struct {
		Records []struct {
			ID     int64
			Status string
		}
		Media []struct {
			ReviewID    int64 `json:"review_id"`
			ActualBytes int   `json:"actual_bytes"`
		}
	}
	if err = json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Records) != 258 || data.Records[0].ID != root || data.Records[0].Status != "approved" || len(data.Media) != 1 || data.Media[0].ReviewID != root || data.Media[0].ActualBytes != 10 {
		t.Fatal("missing frozen facts or incorrect ready media")
	}
	for _, secret := range []string{"DRAFT_SECRET", "FOREIGN", "source_sha256", "request_id", "lease_token", "staging"} {
		if bytes.Contains(b, []byte(secret)) {
			t.Fatalf("unexpected %s", secret)
		}
	}
	if csv := read("reviews.csv"); !bytes.Contains(csv, []byte("'=shopper")) || !bytes.Contains(csv, []byte("\r\n")) {
		t.Fatal("unsafe or non-RFC4180 CSV")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// Materialize against the frozen private object, not a current public URL.
	var first bytes.Buffer
	var originalKey string
	if err := MaterializeExit(ctx, store, dir, exitOpenFunc(func(_ context.Context, k string) (io.ReadCloser, int64, error) {
		originalKey = k
		return io.NopCloser(strings.NewReader("cleanbytes")), 10, nil
	}), &first); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "reviews.zip")
	if err := os.WriteFile(zipPath, first.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	recovered, generation := t.TempDir(), t.TempDir()
	if err := PrepareExitRestore(ctx, store, zipPath, recovered, generation); err != nil {
		t.Fatal(err)
	}
	// H supplies an empty domain and an isolated object generation after it has
	// verified the whole archive; use only the recovered bytes for the second ZIP.
	nativeExec(t, db, `DELETE FROM commerce.review_records`)
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return RestoreExit(ctx, tx, store, recovered) }); err != nil {
		t.Fatal(err)
	}
	after := t.TempDir()
	err = pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error { _, err := StageExit(ctx, tx, store, after); return err })
	if err != nil {
		t.Fatal(err)
	}
	var second bytes.Buffer
	err = MaterializeExit(ctx, store, after, exitOpenFunc(func(_ context.Context, k string) (io.ReadCloser, int64, error) {
		if k != originalKey {
			return nil, 0, os.ErrNotExist
		}
		f, err := os.Open(filepath.Join(generation, k))
		return f, -1, err
	}), &second)
	if err != nil || !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatalf("restored ZIP did not reopen identically: %v", err)
	}
}
