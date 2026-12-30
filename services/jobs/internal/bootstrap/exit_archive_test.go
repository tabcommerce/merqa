package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

// The scheduled jobs build an owner's archive into the dedicated private
// bucket, and an erasure request is reported complete only after the same
// jobs have withdrawn that archive and deleted its objects there.
func TestScheduledExitArchiveAndErasureUsePrivateBucket(t *testing.T) {
	ctx, db := t.Context(), pgtest.FreshDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	store := pgtest.Store(t, db)
	exec(`INSERT INTO consent_daily(day,market,shown,accepted,rejected) VALUES ('2026-01-01', 'us', 11, 1, 0)`)
	sc := &svc.ServiceContext{DB: db, Now: time.Now, Logger: slog.New(slog.DiscardHandler)}
	run := func(name string) bool {
		t.Helper()
		_, jobs, _ := NewJobs(sc)
		for _, j := range jobs {
			if j.Name == name {
				j.Run(ctx)
				return true
			}
		}
		return false
	}
	exec(`INSERT INTO commerce.exit_archives(request_id,requested_by,state) VALUES (gen_random_uuid(), gen_random_uuid(), 'requested')`)
	if run("store_exit_archives") {
		t.Fatal("archives are built without a private bucket")
	}

	var mu sync.Mutex
	bodies, deleted := map[string][]byte{}, 0
	objects := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, inBucket := strings.CutPrefix(r.URL.Path, "/private-exit/exit/stores/"+store.String()+"/")
		if !inBucket || strings.Count(name, "/") != 1 || r.Header.Get("Authorization") == "" || r.URL.RawQuery != "" {
			t.Errorf("not a signed single-object request in the store's archive prefix: %s %s", r.Method, r.URL.Path)
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			digest := sha256.Sum256(body)
			if err != nil || hex.EncodeToString(digest[:]) != r.Header.Get("X-Amz-Content-Sha256") {
				http.Error(w, "body differs from its signed digest", http.StatusBadRequest)
				return
			}
			bodies[name] = body
		case http.MethodGet:
			body, ok := bodies[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(body)
		case http.MethodDelete:
			delete(bodies, name)
			deleted++
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s on the exit bucket", r.Method)
			http.Error(w, "refused", http.StatusMethodNotAllowed)
		}
	}))
	defer objects.Close()
	sc.Config.ExitObjects = assetstore.R2{Endpoint: objects.URL, Bucket: "private-exit", AccessKeyID: "fixture", SecretAccessKey: "fixture", HTTP: objects.Client()}
	sc.Config.ExitStagingDir = t.TempDir()
	if !run("store_exit_archives") {
		t.Fatal("no scheduled archive job with a private bucket")
	}
	var state string
	var generation uuid.UUID
	var files int
	var manifest []byte
	if err := db.QueryRow(ctx, `SELECT state,generation,archive_files,manifest_sha256 FROM commerce.exit_archives`).Scan(&state, &generation, &files, &manifest); err != nil || state != "ready" {
		t.Fatalf("archive after the scheduled run: %q %v", state, err)
	}
	mu.Lock()
	stored := len(bodies)
	published := sha256.Sum256(bodies[generation.String()+"/manifest.json"])
	mu.Unlock()
	if stored != files || files < 2 || hex.EncodeToString(published[:]) != hex.EncodeToString(manifest) {
		t.Fatalf("bucket holds %d objects, slot records %d; manifest digest matches: %t", stored, files, hex.EncodeToString(published[:]) == hex.EncodeToString(manifest))
	}
	if left, err := os.ReadDir(sc.Config.ExitStagingDir); err != nil || len(left) != 0 {
		t.Fatalf("local staging kept %d generations: %v", len(left), err)
	}

	var erasure uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,email) VALUES (gen_random_uuid(), 'subject@example.test') RETURNING id`).Scan(&erasure); err != nil {
		t.Fatal(err)
	}
	progress := func() string {
		t.Helper()
		if !run("privacy_erasures") {
			t.Fatal("no scheduled erasure job")
		}
		var got string
		if err := db.QueryRow(ctx, `SELECT e.state||' archive:'||a.state||' '||a.reason FROM commerce.privacy_erasures e JOIN commerce.exit_archives a ON true WHERE e.id=$1`, erasure).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	// The archive generated before the request is withdrawn at once; its objects still exist.
	if got := progress(); got != "purging archive:withdrawn erasure" {
		t.Fatalf("after the row scan: %s", got)
	}
	mu.Lock()
	stored = len(bodies)
	mu.Unlock()
	if stored != files {
		t.Fatalf("the erasure job touched the bucket: %d of %d objects left", stored, files)
	}
	run("store_exit_archives")
	mu.Lock()
	stored, removed := len(bodies), deleted
	mu.Unlock()
	if stored != 0 || removed != files {
		t.Fatalf("withdrawn generation: %d objects left, %d of %d deleted", stored, removed, files)
	}
	exec(`UPDATE commerce.privacy_erasures SET retry_at=now() WHERE id=$1`, erasure)
	if got := progress(); got != "completed archive:withdrawn erasure" {
		t.Fatalf("after the objects were deleted: %s", got)
	}
	var receipts int
	if err := db.QueryRow(context.Background(), `SELECT count(*) FROM commerce.exit_archive_objects`).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("object receipts left: %d %v", receipts, err)
	}
}
