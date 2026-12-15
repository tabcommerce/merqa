package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/feeds"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestFeedEnrollmentUsesPGAndRefusesLegacyPublication(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE stores SET password_enabled=false WHERE singleton`)

	exec(`INSERT INTO store_runtime(revision,directory) VALUES(1,'{"markets":[{"id":"us","primary":true,"currency":"USD","paths":[{"locale":"en_US","prefix":""}]}]}')`)
	assetsDir := t.TempDir() + "/assets"
	objects := assetstore.FeedObjects(nil, assetsDir)
	exec(`UPDATE domains SET is_primary=false WHERE is_primary`)
	exec(`INSERT INTO domains(host,kind,is_primary) VALUES('shop.feed.test','custom',true)`)
	sc := &svc.ServiceContext{DB: db, Now: time.Now, SealingKey: key, Logger: slog.New(slog.DiscardHandler), Config: svc.Config{
		AssetsDir: assetsDir, PreviewOrigin: "https://{token}.preview.example"}}
	service := NewModules(sc).Feeds
	row, created, err := service.Save(ctx, store, feeds.FeedChoice{Destination: "google", MarketID: "us", Language: "en_US"}, false)
	if err != nil || !created || row.Link == nil || !strings.HasPrefix(*row.Link, "https://shop.feed.test/f/") || row.State != "preparing" {
		t.Fatalf("PG link creation: created=%v state=%s linked=%v err=%v", created, row.State, row.Link != nil, err)
	}
	// Simulate a previously confirmed legacy file on the same connection. It
	// must remain unavailable to v2 even for a matching conditional request.
	const body = "<rss>legacy</rss>"
	digest := sha256.Sum256([]byte(body))
	hash := hex.EncodeToString(digest[:])
	var linkID uuid.UUID
	if err := db.QueryRow(ctx, `UPDATE product_feed_links SET source_site=$1,file_hash=$2,file_size=$3,generated_at=now(),validated_at=now() WHERE true RETURNING id`, "https://former.example", hash, len(body)).Scan(&linkID); err != nil {
		t.Fatal(err)
	}
	if err := objects.PutFeed(ctx, linkID, digest, int64(len(body)), strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE product_feed_links SET error_code='bridge_update_required' WHERE id=$1`, linkID)
	listed, err := service.List(ctx, store)
	if err != nil || len(listed.Feeds) != 2 || listed.Feeds[0].State != "preparing" || listed.Feeds[0].Error != nil {
		t.Errorf("an old Bridge failure changed platform link state: %v", err)
	}
	check := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, *row.Link, nil)
		r.Header.Set("If-None-Match", `W/"`+hash+`"`)
		service.Host(sc.Logger)(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("conditional Feed response=%d, want %d", w.Code, want)
		}
	}
	check(http.StatusServiceUnavailable)
	exec(`UPDATE product_feed_links SET source_site='',error_code='',published_source_id=(SELECT store_id FROM store_identity) WHERE true`)
	check(http.StatusNotModified)
	// Change only the error code while the post-open fetch record is waiting on
	// the link row. Its statement snapshot sees the old available version.
	exec(`UPDATE product_feed_links SET last_fetched_at=NULL,fetched_by=NULL WHERE id=$1`, linkID)
	race, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := db.Begin(race)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(race, `UPDATE product_feed_links SET error_code='bridge_update_required' WHERE id=$1`, linkID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(race, http.MethodGet, *row.Link, nil)
	request.Header.Set("If-None-Match", `W/"`+hash+`"`)
	result := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Host(sc.Logger)(http.NotFoundHandler()).ServeHTTP(result, request)
	}()
	for {
		var waiting bool
		if err := db.QueryRow(race, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, int32(tx.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case <-done:
			t.Fatal("Feed request completed before waiting for the link row")
		default:
		}
	}
	if err := tx.Commit(race); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-race.Done():
		t.Fatal(race.Err())
	}
	var fetched bool
	if err := db.QueryRow(ctx, `SELECT last_fetched_at IS NOT NULL OR fetched_by IS NOT NULL FROM product_feed_links WHERE id=$1`, linkID).Scan(&fetched); err != nil {
		t.Fatal(err)
	}
	if result.Code != http.StatusServiceUnavailable || fetched {
		t.Fatalf("fetch recorded or served after eligibility changed: status=%d fetched=%v", result.Code, fetched)
	}
	exec(`UPDATE product_feed_links SET error_code='' WHERE id=$1`, linkID)
	// Invalidate the publication after admission, while the private object opens.
	bucket := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := db.Exec(ctx, `UPDATE product_feed_links SET published_source_id=gen_random_uuid() WHERE true`); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer bucket.Close()
	service.Objects = assetstore.NewR2ThemeObjects(assetstore.R2{Endpoint: bucket.URL, Bucket: "private", AccessKeyID: "fixture", SecretAccessKey: "fixture", HTTP: bucket.Client()})
	check(http.StatusServiceUnavailable)
	service.Objects = objects
	check(http.StatusServiceUnavailable)
}
