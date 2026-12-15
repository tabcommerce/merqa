package bootstrap

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestScheduledReviewMediaCleanup(t *testing.T) {
	ctx, db := t.Context(), pgtest.FreshDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	store, source := pgtest.Store(t, db), uuid.New()
	exec(`INSERT INTO commerce.review_records(source_id,id,product_id,purchase_binding,body,author,rating,draft_expires_at) VALUES ($1, 11, 1, 'old', '', '', 0, now()-interval '1 hour'), ($1, 12, 2, 'new', '', '', 0, now()+interval '1 hour'), ($1, 13, 3, 'submitted', 'body', 'author', 5, NULL)`, source)
	old, young, expired, ready := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO commerce.review_media_uploads(source_id,review_id,id,request_id,content_type,body_bytes,source_sha256,reserved_at,expires_at,state,actual_bytes,actual_sha256) SELECT $1, n, id, gen_random_uuid(), 'image/png', 10, sha256('src'), expiry-interval '4 minutes', expiry, state, CASE WHEN state='ready' THEN 6 ELSE 0 END, CASE WHEN state='ready' THEN sha256('clean') END FROM (VALUES(11,$2::uuid,now()-interval '1 hour','ready'),(12,$3::uuid,now()+interval '4 minutes','reserved'),(13,$4::uuid,now()-interval '1 hour','reserved'),(13,$5::uuid,now()-interval '1 hour','ready')) AS u(n,id,expiry,state)`, source, old, young, expired, ready)
	exec(`INSERT INTO merchant_media_usage(allocated_bytes) VALUES (35)`)
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.DiscardHandler)}
	run := func() {
		t.Helper()
		_, jobs, _ := NewJobs(sc)
		for _, j := range jobs {
			if j.Name == "review_media_cleanup" {
				j.Run(ctx)
				return
			}
		}
		t.Fatal("no scheduled review cleanup")
	}
	run() // No Woo connection, billing provider or object credentials.
	var used int
	var pending bool
	if err := db.QueryRow(ctx, `SELECT allocated_bytes,EXISTS(SELECT FROM commerce.review_media_uploads WHERE id=$1 AND state='canceled' AND NOT output_cleaned) FROM merchant_media_usage`, old).Scan(&used, &pending); err != nil || used != 19 || !pending {
		t.Fatalf("without objects: used=%d pending=%t err=%v", used, pending, err)
	}
	prefix := fmt.Sprintf("/ugc/stores/%s/reviews/", store)
	output := fmt.Sprintf("11/validated/%s/%x", old, sha256.Sum256([]byte("clean")))
	var fail, attempted atomic.Bool
	fail.Store(true)
	var accepted atomic.Int32
	objects := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.Header.Get("Authorization") == "" || r.URL.RawQuery != "" {
			t.Errorf("not a signed single-object delete: %s %s", r.Method, r.URL.Path)
		}
		switch r.URL.Path {
		case prefix + output:
			attempted.Store(true)
			if fail.Load() {
				w.WriteHeader(503)
				return
			}
		case prefix + "11/stage/" + old.String(), prefix + "13/stage/" + expired.String(), prefix + "13/stage/" + ready.String():
		default:
			t.Errorf("deleted an object still in use or outside the review: %s", r.URL.Path)
		}
		accepted.Add(1)
		w.WriteHeader(204)
	}))
	defer objects.Close()
	sc.Config.ReviewObjects = assetstore.R2{Endpoint: objects.URL, Bucket: "ugc", AccessKeyID: "fixture", SecretAccessKey: "fixture", HTTP: objects.Client()}
	run()
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.review_media_uploads WHERE id=$1 AND NOT output_cleaned AND gc_after>now())`, old).Scan(&pending); err != nil || !attempted.Load() || !pending {
		t.Fatalf("failed DELETE discarded or failed to back off its receipt: %t %v", pending, err)
	}
	fail.Store(false)
	exec(`UPDATE commerce.review_media_uploads SET gc_after=now() WHERE id=$1`, old)
	run() // Restarted sweeper uses the same exact object keys, not a bucket listing.
	run() // Only the acknowledgement allows the expired draft to be forgotten.
	var roots, kept int
	if err := db.QueryRow(ctx, `SELECT allocated_bytes,(SELECT count(*) FROM commerce.review_records),(SELECT count(*) FROM commerce.review_media_uploads WHERE ((id=$1 AND state='ready' AND staging_cleaned AND NOT output_cleaned) OR (id=$2 AND state='reserved' AND NOT staging_cleaned))) FROM merchant_media_usage`, ready, young).Scan(&used, &roots, &kept); err != nil || used != 19 || roots != 2 || kept != 2 || accepted.Load() != 4 {
		t.Fatalf("after retry: used=%d roots=%d kept=%d deletes=%d err=%v", used, roots, kept, accepted.Load(), err)
	}
}
