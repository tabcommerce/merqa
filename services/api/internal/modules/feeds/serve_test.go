package feeds

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/productfeed"
	"tabcommerce.io/platform/assetstore"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/sealedbox"
)

func TestServeFeed(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE stores SET name='feed fixture', password_enabled=false WHERE singleton")
	t.Cleanup(func() { exec("DELETE FROM stores WHERE singleton") })
	// The store has no connection row and no mirror state: a feed is built from its own catalog.
	exec(`INSERT INTO store_runtime(revision,directory) VALUES(1,'{"markets":[{"id":"de","primary":true,"currency":"EUR","countries":["DE"],"paths":[{"locale":"de_DE","prefix":""}],"languages":["de_DE"]}]}') ON CONFLICT(singleton) DO UPDATE SET directory=excluded.directory`)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	objects := assetstore.NewDirectoryThemeObjects(t.TempDir())
	s := &Service{Q: sqlc.New(db), Key: key, Objects: objects, Origin: "https://feeds.example", MultiMarket: true}
	exec("INSERT INTO domains(host,kind,is_primary) VALUES($1,'platform',true)", store.String()+".example")
	choice := FeedChoice{"google", "de", "de_DE"}
	assertListError := func(code string) {
		t.Helper()
		_, err := s.List(ctx, store)
		var response *platformhttp.HumaErrorEnvelope
		if !errors.As(err, &response) || response.GetStatus() != 503 || response.ErrorBody.Code != code {
			t.Fatalf("list error = %v, want 503 %s", err, code)
		}
	}
	s.Objects = nil
	assertListError("feeds_not_configured")
	s.Objects = objects
	meta := FeedChoice{"meta", "de", "de_DE"}
	exec("INSERT INTO store_exit(singleton) VALUES(true)")
	if _, _, err := s.Save(ctx, store, meta, false); err == nil {
		t.Fatal("a store that is leaving enabled a public feed")
	}
	exec("DELETE FROM store_exit WHERE true")
	if _, created, err := s.Save(ctx, store, meta, false); err != nil || !created {
		t.Fatalf("feed link of a store without a connection: %v", err)
	}
	if status, err := s.List(ctx, store); err != nil || !status.BridgeReady || !status.StorefrontPublic {
		t.Fatalf("feed status of a store without a connection: %+v %v", status, err)
	}
	if err := s.Delete(ctx, store, meta); err != nil {
		t.Fatal(err)
	}
	row, created, err := s.Save(ctx, store, choice, false)
	if err != nil || !created {
		t.Fatal(row, created, err)
	}
	var logs bytes.Buffer
	handler := s.Host(slog.New(slog.NewTextHandler(&logs, nil)))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(299) }))
	get := func(url string, headers map[string]string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", url, nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("response %d, want %d", w.Code, want)
		}
		return w
	}
	url := *row.Link
	if get(url, nil, 503).Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After")
	}
	get("https://feeds.example/api/v1/feeds", nil, 404)
	get("https://admin.example/f/bad/google-de-de_DE.xml", nil, 404)
	links, err := s.Q.ListFeedLinks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(t.TempDir(), "rss")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	const body = "<rss>fixture</rss>"
	_, _ = file.WriteString(body)
	sum := sha256.Sum256([]byte(body))
	if err = objects.PutFeed(ctx, links[0].ID, sum, int64(len(body)), file); err != nil {
		t.Fatal(err)
	}
	// Exercise the Jobs publication statement through the API's public route and Admin view. Jobs publishes
	// under the store's own source.
	source := nativesource.ID(store)
	for _, q := range roletest.Queries(t, "../../../../jobs/internal/persistence/postgres/sqlc/feed_generation.sql.go") {
		if q.Name == "PublishFeedGeneration" {
			raw, err := json.Marshal([]map[string]any{{"file_hash": hex.EncodeToString(sum[:]), "link_id": links[0].ID, "object_id": links[0].ID, "file_size": len(body), "items": 1, "published_key": (productfeed.Key{Market: "de", Language: "de_DE"}).ObjectID(store)}})
			if err != nil {
				t.Fatal(err)
			}
			exec(q.SQL, source, raw)
		}
	}
	get(url, nil, 200)
	fresh, err := s.List(ctx, store)
	if err != nil || fresh.Feeds[0].State != "ready" {
		t.Fatalf("new file with moving watermark: %+v %v", fresh, err)
	}
	// A rule change keeps serving the old link while Admin reports the pending replacement.
	exec("INSERT INTO feed_id_rules(destination,base,choice,plugin,evidence) VALUES('google','sku','known','merchant','merchant')")
	pending, err := s.List(ctx, store)
	if err != nil || pending.Feeds[0].State != "preparing" || pending.Feeds[0].ServingGeneratedAt == nil {
		t.Fatalf("changed rule: %+v %v", pending, err)
	}
	get(url, nil, 200)
	exec("DELETE FROM feed_id_rules WHERE true")
	w := get(url, map[string]string{"Accept-Encoding": "gzip"}, 200)
	gz, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(gz)
	if err != nil || string(b) != body {
		t.Fatal(err, string(b))
	}
	tag := w.Header().Get("ETag")
	if tag == "" {
		t.Fatal("missing ETag")
	}
	conditional := get(url, map[string]string{"If-None-Match": tag, "Accept-Encoding": "gzip"}, 304)
	// A file published from another source (a former connection's) is not the store's feed.
	exec(`UPDATE product_feed_links SET published_source_id=gen_random_uuid() WHERE true`)
	get(url, map[string]string{"If-None-Match": tag}, 503)
	if stale, err := s.List(ctx, store); err != nil || stale.Feeds[0].State != "preparing" {
		t.Fatalf("a file of another source reads as ready: %+v %v", stale, err)
	}
	exec(`UPDATE product_feed_links SET published_source_id=$1 WHERE true`, source)
	exec("INSERT INTO store_exit(singleton) VALUES(true)")
	get(url, map[string]string{"If-None-Match": tag}, 503)
	exec("DELETE FROM store_exit WHERE true")
	for _, response := range []*httptest.ResponseRecorder{w, conditional} {
		if response.Header().Get("X-Content-Type-Options") != "nosniff" || response.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
			t.Errorf("RSS response %d lacks document isolation", response.Code)
		}
	}
	listed, err := s.List(ctx, store)
	if err != nil || listed.Feeds[0].LastFetchedAt == nil {
		t.Fatal(listed, err)
	}
	reset, _, err := s.Save(ctx, store, choice, true)
	if err != nil {
		t.Fatal(err)
	}
	get(url, nil, 404)
	get(*reset.Link, nil, 200)
	for _, column := range []string{"edge_paused", "billing_paused", "password_enabled"} {
		exec("UPDATE stores SET " + column + "=true WHERE singleton")
		get(*reset.Link, nil, 503)
		exec("UPDATE stores SET " + column + "=false WHERE singleton")
	}
	exec("UPDATE stores SET suspended_at=now() WHERE singleton")
	get(*reset.Link, nil, 503)
	exec("UPDATE stores SET suspended_at=NULL WHERE singleton")
	exec("UPDATE product_feed_links SET validated_at=$1 WHERE true", time.Now().Add(-73*time.Hour))
	get(*reset.Link, map[string]string{"If-None-Match": tag}, 503)
	exec("UPDATE product_feed_links SET validated_at=now()+interval '1 day' WHERE true")
	get(*reset.Link, map[string]string{"If-None-Match": tag}, 503)
	exec("UPDATE product_feed_links SET validated_at=now() WHERE true")
	exec("UPDATE product_feed_links SET generated_at=now()-interval '73 hours' WHERE true")
	get(*reset.Link, nil, 200)
	confirmed, err := s.List(ctx, store)
	if err != nil || confirmed.Feeds[0].ServingGeneratedAt == nil || time.Since(*confirmed.Feeds[0].GeneratedAt) < 72*time.Hour {
		t.Fatal("confirmation changed generation time", confirmed, err)
	}
	exec("UPDATE product_feed_links SET generated_at=now() WHERE true")
	s.Objects = nil
	get(*reset.Link, map[string]string{"If-None-Match": tag}, 503)
	s.Objects = objects
	// A connection row, were one left behind unverified and under another source, is not read.

	get(*reset.Link, nil, 200)
	if strings.Contains(logs.String(), strings.Split(url, "/")[4]) || logs.Len() == 0 {
		t.Fatal("access logs must redact bearer paths")
	}
	// Link revocation commits while private storage is unavailable. Repeated deletion can succeed.
	s.Objects = nil
	if err = s.Delete(ctx, store, choice); err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, store, choice); err != nil {
		t.Fatal(err)
	}
	get(*reset.Link, nil, 404)
}
