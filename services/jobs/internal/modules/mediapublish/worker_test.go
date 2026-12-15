package mediapublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestMediaJobsPublishValidatedPDFAndReclaimPrivateObjects(t *testing.T) {
	qpdf, err := exec.LookPath("qpdf")
	if err != nil {
		t.Skip("install qpdf to run the PDF job")
	}
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	// Stay clear of current-time API fixtures in parallel Go packages.
	now := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	valid, spoofed := validPDF(), []byte("<html>Pretending to be a PDF</html>")
	seed := func(body []byte) (upload, published uuid.UUID) {
		t.Helper()
		upload, published = uuid.New(), uuid.New()
		sum := sha256.Sum256(body)
		_, err := db.Exec(t.Context(), `INSERT INTO merchant_media_uploads(id,request_id,content_type,body_bytes,source_sha256,state,reserved_at,expires_at,publication_id,validation_due_at,validation_deadline) VALUES ($1, $2, 'application/pdf', $3, $4, 'queued', $5, $6, $7, $5, $8)`, upload, uuid.New(), len(body), sum[:], now, now.Add(5*time.Minute), published, now.Add(20*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return upload, published
	}
	validID, publication := seed(valid)
	spoofID, _ := seed(spoofed)
	_, err = db.Exec(t.Context(), `INSERT INTO merchant_media_usage(allocated_bytes) VALUES ($1)`, len(valid)+len(spoofed))
	if err != nil {
		t.Fatal(err)
	}
	stagePrefix := "/private-media/stores/" + store.String() + "/stage/"
	publicPrefix := "/public-media/stores/" + store.String() + "/uploads/"
	objects := map[string][]byte{stagePrefix + validID.String(): valid, stagePrefix + spoofID.String(): spoofed}
	var mu sync.Mutex
	putCount := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, stagePrefix):
			object, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(object)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, publicPrefix):
			putCount++
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			w.WriteHeader(200)
		case r.Method == http.MethodDelete && (strings.HasPrefix(r.URL.Path, stagePrefix) || strings.HasPrefix(r.URL.Path, publicPrefix)):
			delete(objects, r.URL.Path)
			w.WriteHeader(204)
		default:
			w.WriteHeader(403)
		}
	}))
	defer server.Close()
	stage := assetstore.R2{Endpoint: server.URL, Bucket: "private-media", AccessKeyID: "test", SecretAccessKey: "secret", HTTP: server.Client()}
	public := stage
	public.Bucket = "public-media"
	worker := Worker{DB: db, Stage: stage, Public: public, PDFTool: qpdf, Now: func() time.Time { return now }}
	if err := worker.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	var state, publicKey string
	row := func(id uuid.UUID) {
		t.Helper()
		if err := db.QueryRow(t.Context(), `SELECT state, public_key FROM merchant_media_uploads WHERE id=$1`, id).Scan(&state, &publicKey); err != nil {
			t.Fatal(err)
		}
	}
	row(validID)
	if state != "ready" || !strings.HasPrefix(publicKey, "stores/"+store.String()+"/uploads/"+publication.String()+"/") || strings.Contains(publicKey, validID.String()) {
		t.Fatal("PDF publication did not finalize its private publication generation")
	}
	mu.Lock()
	publishedBody, puts := objects["/public-media/"+publicKey], putCount
	mu.Unlock()
	if !bytes.Equal(publishedBody, valid) || puts != 1 {
		t.Fatal("validated PDF did not publish exactly once")
	}
	row(spoofID)
	if state != "rejected" || publicKey != "" {
		t.Fatal("spoofed PDF gained a public key")
	}
	var used int
	if err := db.QueryRow(t.Context(), `SELECT allocated_bytes FROM merchant_media_usage`).Scan(&used); err != nil || used != len(valid) {
		t.Fatalf("rejected upload did not release quota: %d %v", used, err)
	}
	now = now.Add(6*time.Minute + time.Second)
	if err := worker.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := objects[stagePrefix+validID.String()]; ok || len(objects) != 1 {
		t.Fatal("private staging survived its last possible signed write")
	}
}

func TestMediaPublicationReclaimsLeasesButNeverFinalizesAfterDeadline(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	now := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	digest := sha256.Sum256(validPDF())
	id := uuid.New()
	_, err := db.Exec(t.Context(), `INSERT INTO merchant_media_uploads(id,request_id,content_type,body_bytes,source_sha256,state,reserved_at,expires_at,validation_due_at,validation_deadline) VALUES ($1, $2, 'application/pdf', $3, $4, 'queued', $5, $6, $5, $7)`, id, uuid.New(), len(validPDF()), digest[:], now, now.Add(5*time.Minute), now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(db)
	if _, err := db.Exec(t.Context(), `INSERT INTO merchant_media_usage(allocated_bytes) VALUES ($1)`, len(validPDF())); err != nil {
		t.Fatal(err)
	}
	oldLease, newLease := pgtype.UUID{Bytes: uuid.New(), Valid: true}, pgtype.UUID{Bytes: uuid.New(), Valid: true}
	if job, err := q.ClaimMediaPublication(t.Context(), sqlc.ClaimMediaPublicationParams{NowAt: pgTime(now), LeaseID: oldLease}); err != nil || job.ID != id {
		t.Fatalf("initial claim: %+v, %v", job, err)
	}
	record := sqlc.RecordMediaPublicationKeyParams{ID: id, LeaseID: oldLease, NowAt: pgTime(now), PublicKey: "not-advertised"}
	if count, err := q.RecordMediaPublicationKey(t.Context(), record); err != nil || count != 1 {
		t.Fatalf("current lease failed to record its candidate: %d %v", count, err)
	}
	if _, err := q.ClaimMediaPublication(t.Context(), sqlc.ClaimMediaPublicationParams{NowAt: pgTime(now.Add(time.Minute)), LeaseID: newLease}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("active lease must exclude other workers: %v", err)
	}
	if job, err := q.ClaimMediaPublication(t.Context(), sqlc.ClaimMediaPublicationParams{NowAt: pgTime(now.Add(91 * time.Second)), LeaseID: newLease}); err != nil || job.ID != id || job.ValidationAttempts != 2 {
		t.Fatalf("expired lease did not resume: %+v, %v", job, err)
	}
	record.NowAt = pgTime(now.Add(100 * time.Second))
	if count, err := q.RecordMediaPublicationKey(t.Context(), record); err != nil || count != 0 {
		t.Fatalf("replaced lease kept its write authority: %d %v", count, err)
	}
	for _, tc := range []struct {
		lease pgtype.UUID
		after time.Duration
	}{
		{oldLease, 100 * time.Second},
		{newLease, 121 * time.Second},
	} {
		changed, err := q.ReadyMediaPublication(t.Context(), sqlc.ReadyMediaPublicationParams{ID: id, LeaseID: tc.lease, NowAt: pgTime(now.Add(tc.after)), PublicKey: "not-advertised"})
		if err != nil || changed != 0 {
			t.Fatalf("obsolete lease or late result changed %d rows: %v", changed, err)
		}
	}
	if err := q.ReclaimExpiredMediaBatch(t.Context(), pgTime(now.Add(182*time.Second))); err != nil {
		t.Fatal(err)
	}
	var state string
	var used int64
	if err := db.QueryRow(t.Context(), `SELECT u.state,m.allocated_bytes FROM merchant_media_uploads u JOIN merchant_media_usage m ON true WHERE u.id=$1`, id).Scan(&state, &used); err != nil || state != "expired" || used != 0 {
		t.Fatalf("expired validation did not resolve: %s, %d bytes, %v", state, used, err)
	}
}

func TestMediaJobsRecoverAnAmbiguousRasterWrite(t *testing.T) {
	tool, err := exec.LookPath("magick")
	if err != nil {
		t.Skip("install the Jobs raster tool to exercise publication and cleanup")
	}
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	id := uuid.New()
	now := time.Date(2020, 1, 3, 0, 0, 0, 0, time.UTC)
	raw := append(rasterPNG(t, 6, 4), []byte("this tail must not be published")...)
	digest := sha256.Sum256(raw)
	_, err = db.Exec(t.Context(), `INSERT INTO merchant_media_uploads(id,request_id,content_type,body_bytes,source_sha256,state,reserved_at,expires_at,validation_due_at,validation_deadline) VALUES ($1, $2, 'image/png', $3, $4, 'queued', $5, $6, $5, $7)`, id, uuid.New(), len(raw), digest[:], now, now.Add(5*time.Minute), now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO merchant_media_usage(allocated_bytes) VALUES ($1)`, len(raw)); err != nil {
		t.Fatal(err)
	}
	stagePath := "/private-media/stores/" + store.String() + "/stage/" + id.String()
	publicPrefix := "/public-media/stores/" + store.String() + "/uploads/"
	objects := map[string][]byte{stagePath: raw}
	var mu sync.Mutex
	writes := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == stagePath:
			_, _ = w.Write(objects[r.URL.Path])
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, publicPrefix):
			var saved string
			if err := db.QueryRow(r.Context(), `SELECT public_key FROM merchant_media_uploads WHERE id=$1 AND state='publishing'`, id).Scan(&saved); err != nil || "/public-media/"+saved != r.URL.Path {
				t.Errorf("the exact publication key was not persisted before the public write: %v", err)
			}
			writes++
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.Method == http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	stage := assetstore.R2{Endpoint: server.URL, Bucket: "private-media", AccessKeyID: "test", SecretAccessKey: "secret", HTTP: server.Client()}
	public := stage
	public.Bucket = "public-media"
	worker := Worker{DB: db, Stage: stage, Public: public, RasterTool: tool, Now: func() time.Time { return now }}
	if err := worker.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	var state, key string
	if err := db.QueryRow(t.Context(), `SELECT state, public_key FROM merchant_media_uploads WHERE id=$1`, id).Scan(&state, &key); err != nil || state != "queued" || key == "" {
		t.Fatalf("ambiguous write must stay queued with a cleanup key: %s %q %v", state, key, err)
	}
	mu.Lock()
	written := objects["/public-media/"+key]
	count := writes
	mu.Unlock()
	if count != 1 || len(written) == 0 || !strings.HasSuffix(key, fmt.Sprintf("/%x.png", sha256.Sum256(written))) || bytes.Contains(written, []byte("this tail")) {
		t.Fatal("public object did not match its validated output digest")
	}
	now = now.Add(7 * time.Minute)
	if err := worker.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(objects) != 0 {
		t.Fatal("an expired publication left staged or unadvertised objects")
	}
}

func TestMediaPublicationDueClaimAndQuotaAdjustment(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	now := time.Date(2020, 1, 3, 0, 0, 0, 0, time.UTC)
	digest := sha256.Sum256(validPDF())
	seed := func(due time.Time, size int64) uuid.UUID {
		t.Helper()
		id := uuid.New()
		_, err := db.Exec(ctx, `INSERT INTO merchant_media_uploads(id,request_id,content_type,body_bytes,source_sha256,state,reserved_at,expires_at,validation_due_at,validation_deadline) VALUES ($1, $2, 'image/png', $3, $4, 'queued', $5, $6, $7, $8)`, id, uuid.New(), size, digest[:], now, now.Add(5*time.Minute), due, now.Add(20*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// The oldest due upload must appear in the first bounded claim.
	for i := range 10 {
		seed(now.Add(time.Duration(i)*time.Second), 100)
	}
	earliest := seed(now.Add(-time.Second), 100)
	{
		if _, err := db.Exec(ctx, `INSERT INTO merchant_media_usage(allocated_bytes) VALUES (1000)`); err != nil {
			t.Fatal(err)
		}
	}
	q := sqlc.New(db)
	lease := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	jobs, err := q.ClaimMediaPublications(ctx, sqlc.ClaimMediaPublicationsParams{LeaseID: lease, NowAt: pgTime(now.Add(30 * time.Second))})
	if err != nil || len(jobs) != 8 {
		t.Fatalf("expected batch of 8, got %d: %v", len(jobs), err)
	}
	foundEarliest := false
	for _, job := range jobs {
		if job.ID == earliest {
			foundEarliest = true
		}
	}
	if !foundEarliest {
		t.Fatal("oldest due upload was omitted from the batch")
	}
	// Finalizing an expanded re-encoded image must adjust both body_bytes and allocated_bytes.
	if _, err := q.RecordMediaPublicationKey(ctx, sqlc.RecordMediaPublicationKeyParams{PublicKey: "stores/" + store.String() + "/uploads/pub/expanded.png", ID: earliest, LeaseID: lease, NowAt: pgTime(now.Add(30 * time.Second))}); err != nil {
		t.Fatal(err)
	}
	worker := Worker{DB: db, Now: func() time.Time { return now.Add(30 * time.Second) }}
	if err := worker.finalizeReady(ctx, store, earliest, lease, "stores/"+store.String()+"/uploads/pub/expanded.png", 5000, 100); err != nil {
		t.Fatal(err)
	}
	var allocated, recorded int64
	if err := db.QueryRow(ctx, `SELECT allocated_bytes FROM merchant_media_usage`).Scan(&allocated); err != nil || allocated != 5900 {
		t.Fatalf("allocated_bytes should reflect expanded output (1000 + 4900 = 5900), got %d: %v", allocated, err)
	}
	if err := db.QueryRow(ctx, `SELECT body_bytes FROM merchant_media_uploads WHERE id=$1`, earliest).Scan(&recorded); err != nil || recorded != 5000 {
		t.Fatalf("body_bytes should reflect expanded output (5000), got %d: %v", recorded, err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.media_files WHERE idempotency_key=$1 AND size_bytes=5000 AND mime_type='image/png'`, earliest.String()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("published media files=%d error=%v", count, err)
	}

}

// JOB-04: the job's own timeout covers the longest transfer budget and stays inside the lease.
func TestJobTimeoutCoversVideoBudgetWithinLease(t *testing.T) {
	if JobTimeout <= videoBudget || JobTimeout > videoLease {
		t.Fatalf("job timeout %s must exceed the video budget %s and not the lease %s", JobTimeout, videoBudget, videoLease)
	}
}

// JOB-04: cancelling the worker mid-transfer hands the claim back without spending an attempt.
func TestCancelledPublicationKeepsItsAttempt(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	now := time.Date(2019, 6, 1, 0, 0, 0, 0, time.UTC)
	upload := uuid.New()
	body := validPDF()
	sum := sha256.Sum256(body)
	if _, err := db.Exec(t.Context(), `INSERT INTO merchant_media_uploads(id,request_id,content_type,body_bytes,source_sha256,state,reserved_at,expires_at,publication_id,validation_due_at,validation_deadline) VALUES ($1, $2, 'application/pdf', $3, $4, 'queued', $5, $6, $7, $5, $8)`, upload, uuid.New(), len(body), sum[:], now, now.Add(5*time.Minute), uuid.New(), now.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			select {
			case started <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		w.WriteHeader(403)
	}))
	defer server.Close()
	stage := assetstore.R2{Endpoint: server.URL, Bucket: "private-media", AccessKeyID: "test", SecretAccessKey: "secret", HTTP: server.Client()}
	public := stage
	public.Bucket = "public-media"
	worker := Worker{DB: db, Stage: stage, Public: public, PDFTool: "/nonexistent/qpdf", Now: func() time.Time { return now }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("transfer never started")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not stop")
	}
	var state string
	var attempts int
	var leased bool
	if err := db.QueryRow(t.Context(), `SELECT state, validation_attempts, validation_lease IS NOT NULL FROM merchant_media_uploads WHERE id=$1`, upload).Scan(&state, &attempts, &leased); err != nil {
		t.Fatal(err)
	}
	if state != "queued" || attempts != 0 || leased {
		t.Fatalf("cancelled publication left state=%s attempts=%d leased=%v", state, attempts, leased)
	}
}
