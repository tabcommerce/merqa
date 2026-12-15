package themesnapshots

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	cloudsqlc "tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	jobsqlc "tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/cfbrowser"
	"tabcommerce.io/platform/pgtest"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 48, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestThemeSnapshotWorkerLifecycleAndRecovery(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	mainTheme, draftTheme := uuid.New(), uuid.New()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	exec(`INSERT INTO themes(id,name,role,version) VALUES ($1, 'Live', 'main', 2), ($2, 'Draft', 'unpublished', 1)`, mainTheme, draftTheme)
	exec(`INSERT INTO theme_revisions(theme_id,theme_version,source,digest) VALUES ($1, 2, 'save', sha256('main-v2'::bytea)), ($2, 1, 'install', sha256('draft-v1'::bytea))`, mainTheme, draftTheme)
	exec(`INSERT INTO theme_snapshots(theme_id,state,next_attempt_at) VALUES ($1, 'pending', $3), ($2, 'pending', $4)`, mainTheme, draftTheme, now.Add(-time.Second), now.Add(-10*time.Second))

	var failNext atomic.Bool
	var bumpDuringCapture atomic.Bool
	var seenURLs []string
	rawShot := append(testPNG(t, 1280, 800), []byte("SNAPSHOT-TAIL-JUNK")...)

	cfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL string `json:"url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		seenURLs = append(seenURLs, req.URL)
		if failNext.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if bumpDuringCapture.Swap(false) {
			// Simulate the merchant saving a newer theme version mid-screenshot.
			_, _ = db.Exec(ctx, `UPDATE themes SET version = version + 1 WHERE id=$1`, mainTheme)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(rawShot)
	}))
	defer cfServer.Close()

	svc := &Service{
		DB:            db,
		Objects:       objects,
		PreviewOrigin: "https://{token}.preview.merqa.test",
		Now:           func() time.Time { return now },
		Browser: &cfbrowser.Client{
			HTTP:      cfServer.Client(),
			BaseURL:   cfServer.URL,
			AccountID: "0123456789abcdef0123456789abcdef",
			Token:     "cf-browser-token",
		},
	}

	// 1. Live theme is prioritized first even though draft had an earlier next_attempt_at;
	// simulate version drift mid-capture so mainTheme commits its image AND re-queues to pending.
	bumpDuringCapture.Store(true)
	if err := svc.RunBatch(ctx, 1); err != nil {
		t.Fatalf("RunBatch(1): %v", err)
	}
	if len(seenURLs) != 1 || !strings.HasSuffix(seenURLs[0], ".preview.merqa.test/") {
		t.Fatalf("expected preview URL capture, got %v", seenURLs)
	}
	var state string
	var capturedVer int64
	var objID uuid.UUID
	if err := db.QueryRow(ctx, `SELECT state, captured_version, object_id FROM theme_snapshots WHERE theme_id=$1`, mainTheme).Scan(&state, &capturedVer, &objID); err != nil {
		t.Fatal(err)
	}
	if state != "pending" || capturedVer != 2 || objID == uuid.Nil {
		t.Fatalf("expected drifted snapshot to save v2 and requeue pending, got state=%s ver=%d obj=%s", state, capturedVer, objID)
	}
	// Temporary preview session must be cleaned up immediately.
	var sessions int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM preview_sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("expected 0 leftover preview sessions, got %d (err=%v)", sessions, err)
	}

	// 2. Advance past requeue debounce: mainTheme captures v3 and settles to ready; draftTheme fails and backs off.
	now = now.Add(30 * time.Second)
	if err := svc.RunBatch(ctx, 1); err != nil {
		t.Fatalf("RunBatch(1) v3: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT state, captured_version FROM theme_snapshots WHERE theme_id=$1`, mainTheme).Scan(&state, &capturedVer); err != nil {
		t.Fatal(err)
	}
	if state != "ready" || capturedVer != 3 {
		t.Fatalf("expected mainTheme ready at v3, got state=%s ver=%d", state, capturedVer)
	}

	// 3. Failure records attempt + backoff and still deletes temporary preview session.
	failNext.Store(true)
	if err := svc.RunBatch(ctx, 1); err != nil {
		t.Fatalf("RunBatch failure should be recorded per row, got err=%v", err)
	}
	var attempts int
	var lastErr string
	if err := db.QueryRow(ctx, `SELECT state, attempts, last_error FROM theme_snapshots WHERE theme_id=$1`, draftTheme).Scan(&state, &attempts, &lastErr); err != nil {
		t.Fatal(err)
	}
	if state != "failed" || attempts != 1 || lastErr == "" {
		t.Fatalf("expected failed attempt 1, got state=%s attempts=%d err=%q", state, attempts, lastErr)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM preview_sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("expected 0 leftover preview sessions after failure, got %d", sessions)
	}

	// 3b. Once the backoff has elapsed the sweep claims the failed row again (failed -> capturing) and a
	// second failure counts as attempt 2 with the next backoff.
	requests := len(seenURLs)
	now = now.Add(backoffForAttempt(1) + time.Second)
	if err := svc.RunBatch(ctx, 1); err != nil {
		t.Fatalf("RunBatch after backoff: %v", err)
	}
	var next time.Time
	if err := db.QueryRow(ctx, `SELECT state, attempts, next_attempt_at FROM theme_snapshots WHERE theme_id=$1`, draftTheme).Scan(&state, &attempts, &next); err != nil {
		t.Fatal(err)
	}
	if len(seenURLs) != requests+1 || state != "failed" || attempts != 2 || !next.Equal(now.Add(backoffForAttempt(2))) {
		t.Fatalf("expected the elapsed backoff to retry once and record attempt 2, got requests=%d state=%s attempts=%d next=%s", len(seenURLs)-requests, state, attempts, next)
	}

	// 3c. At the attempts cap the sweep stops claiming the row, however long it waits.
	exec(`UPDATE theme_snapshots SET attempts=$2, next_attempt_at=$3 WHERE theme_id=$1`, draftTheme, maxAttempts, now.Add(-time.Hour))
	requests = len(seenURLs)
	if err := svc.RunBatch(ctx, 2); err != nil {
		t.Fatalf("RunBatch at the cap: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT state, attempts FROM theme_snapshots WHERE theme_id=$1`, draftTheme).Scan(&state, &attempts); err != nil {
		t.Fatal(err)
	}
	if len(seenURLs) != requests || state != "failed" || attempts != maxAttempts {
		t.Fatalf("expected no claim at the cap, got requests=%d state=%s attempts=%d", len(seenURLs)-requests, state, attempts)
	}

	// 3d. A theme change or publication re-queues the snapshot: a ready row and a capped failed row both go
	// back to pending with attempts reset (the query the scheduled publication runs; the API's
	// EnqueueThemeSnapshot after each revision and publication is the same statement).
	q := jobsqlc.New(db)
	for _, theme := range []uuid.UUID{mainTheme, draftTheme} {
		if err := q.EnqueueScheduledThemeSnapshot(ctx, theme); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(ctx, `SELECT state, attempts FROM theme_snapshots WHERE theme_id=$1`, theme).Scan(&state, &attempts); err != nil {
			t.Fatal(err)
		}
		if state != "pending" || attempts != 0 {
			t.Fatalf("expected the enqueue to reset %s to pending, got state=%s attempts=%d", theme, state, attempts)
		}
	}
	// The enqueue debounces with the database clock; move the worker's clock past it.
	now = time.Now().UTC().Add(time.Minute)
	failNext.Store(false)
	if err := svc.RunBatch(ctx, 1); err != nil {
		t.Fatalf("RunBatch after re-queue: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT state, captured_version FROM theme_snapshots WHERE theme_id=$1`, mainTheme).Scan(&state, &capturedVer); err != nil {
		t.Fatal(err)
	}
	if state != "ready" || capturedVer != 3 {
		t.Fatalf("expected the re-queued live theme captured again, got state=%s ver=%d", state, capturedVer)
	}

	// 4. Stale capturing lease recovers automatically once lease expires.
	exec(`UPDATE theme_snapshots SET state='capturing', next_attempt_at=$2 WHERE theme_id=$1`, draftTheme, now.Add(-time.Second))
	failNext.Store(false)
	if err := svc.RunBatch(ctx, 2); err != nil {
		t.Fatalf("RunBatch lease recovery: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT state, captured_version FROM theme_snapshots WHERE theme_id=$1`, draftTheme).Scan(&state, &capturedVer); err != nil {
		t.Fatal(err)
	}
	if state != "ready" || capturedVer != 1 {
		t.Fatalf("expected recovered draftTheme ready at v1, got state=%s ver=%d", state, capturedVer)
	}
}

func TestSnapshotLockTimeoutKeepsLease(t *testing.T) {
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	theme := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO themes(id,name,role) VALUES ($1, 'test', 'main')`, theme); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO theme_snapshots(theme_id,state,next_attempt_at) VALUES ($1, 'capturing', now()+interval '3 minutes')`, theme); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO theme_revisions(theme_id,theme_version,source,digest) VALUES ($1, 1, 'save', sha256('fixture'::bytea))`, theme); err != nil {
		t.Fatal(err)
	}
	// Conflict with the FK check when the worker inserts its preview session.
	holder, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	if _, err := holder.Exec(ctx, "SELECT id FROM themes WHERE id=$1 FOR UPDATE", theme); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config()
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "100ms"
	worker, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	s := Service{DB: worker}
	err = s.captureOne(ctx, nil, cloudsqlc.ClaimDueThemeSnapshotsRow{StoreID: store, ThemeID: theme})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Errorf("capture error %v", err)
	}
	var state string
	var attempts int
	if err := db.QueryRow(ctx, `SELECT state,attempts FROM theme_snapshots WHERE theme_id=$1`, theme).Scan(&state, &attempts); err != nil || state != "capturing" || attempts != 0 {
		t.Fatalf("state=%s attempts=%d err=%v", state, attempts, err)
	}
}
