package reviews

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/publichttp"
)

// Supply only the TCP destination in tests. The request still goes through a TLS
// server and certificate checks; the production fetcher has no private-host option.
func importPhotoTestTransport(up *httptest.Server) *http.Transport {
	tr := up.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, up.Listener.Addr().String())
	}
	return tr
}

func TestImportPhotosQueuePrivateBytesOnlyForNewMatchedRow(t *testing.T) {
	i, a, _ := reviewUploadFixture(t)
	s, ctx := RecordStore{i.DB}, t.Context()
	scope := RecordScope{a.StoreID, a.SourceID}
	var pngBody bytes.Buffer
	if err := png.Encode(&pngBody, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	var gets, puts atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("sent credentials to photo origin")
		}
		switch r.URL.Path {
		case "/photo":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(pngBody.Bytes())
		case "/bad":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, "not a photo")
		default:
			t.Errorf("fetched unrelated path: %s", r.URL.Path)
		}
	}))
	defer up.Close()
	stage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		puts.Add(1)
		b, err := io.ReadAll(r.Body)
		if r.Method != "PUT" || !strings.Contains(r.URL.Path, "/stage/") || !validFixtureSignature(r, i.Stage.SecretAccessKey, time.Now().Unix()) || r.Header.Get("Content-Type") != "image/png" || err != nil || !bytes.Equal(b, pngBody.Bytes()) {
			t.Error("unexpected private staging request")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer stage.Close()
	i.Stage.Endpoint, i.Stage.HTTP = stage.URL, stage.Client()
	photos := NewImportPhotos(i, scope)
	photos.transport = importPhotoTestTransport(up)
	row := ImportRow{Key: strings.Repeat("a", 64), Product: ImportProduct{Handle: "green"}, Rating: 3, Author: "Amy", Body: "Good", Date: "2024-05-05", Source: "judgeme", Photos: []string{"https://example.com/photo", "https://example.com/bad"}}
	resolve := func(_ context.Context, sc RecordScope, _ []ImportProduct) (map[ImportProduct]int64, error) {
		if sc != scope {
			t.Fatal("foreign catalog lookup")
		}
		return map[ImportProduct]int64{row.Product: 32}, nil
	}
	duplicate := row
	duplicate.Photos = []string{"https://example.com/replacement"}
	missing := duplicate
	missing.Key = strings.Repeat("f", 64)
	missing.Product = ImportProduct{ID: 99}
	req := ImportRequest{DryRun: true, Rows: []ImportRow{row, duplicate, missing}}
	out, err := s.Import(ctx, scope, req, resolve, photos)
	if err != nil || len(out) != 3 || out[0].Outcome != "ready" || gets.Load() != 0 || puts.Load() != 0 {
		t.Fatalf("dry run: %+v %v", out, err)
	}
	req.DryRun = false
	out, err = s.Import(ctx, scope, req, resolve, photos)
	if err != nil || len(out) != 3 || out[0].Outcome != "created" || !strings.Contains(strings.Join(out[0].Warnings, " "), "Photo 2 skipped") || out[1].Outcome != "exists" || out[2].Outcome != "invalid" || gets.Load() != 2 || puts.Load() != 1 {
		t.Fatalf("apply: %+v %v, gets=%d puts=%d", out, err, gets.Load(), puts.Load())
	}
	id := out[0].ReviewID
	req.Rows = []ImportRow{duplicate}
	out, err = s.Import(ctx, scope, req, resolve, photos)
	if err != nil || out[0].Outcome != "exists" || out[0].ReviewID != id || gets.Load() != 2 || puts.Load() != 1 {
		t.Fatalf("retry: %+v %v", out, err)
	}
	var state string
	var approved, size int64
	var digest []byte
	err = i.DB.QueryRow(ctx, `SELECT state,approved_version,body_bytes,source_sha256 FROM commerce.review_media_uploads WHERE source_id=$1 AND review_id=$2`, scope.Source, id).Scan(&state, &approved, &size, &digest)
	sum := sha256.Sum256(pngBody.Bytes())
	if err != nil || state != "queued" || approved != 0 || size != int64(pngBody.Len()) || !bytes.Equal(digest, sum[:]) {
		t.Fatalf("private receipt: %s approval=%d size=%d err=%v", state, approved, size, err)
	}
	r, err := s.Moderate(ctx, scope, Moderation{ID: id, Action: "approve", Version: "1", Key: strings.Repeat("m", 16)})
	if err != nil || len(r.Media) != 0 {
		t.Fatalf("queued media was approvable: %+v %v", r, err)
	}
}

func TestImportPhotosRequireLiveScopeAndAllowanceBeforeGET(t *testing.T) {
	i, a, _ := reviewUploadFixture(t)
	scope := RecordScope{a.StoreID, a.SourceID}
	var requests atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1); w.WriteHeader(http.StatusNotFound) }))
	defer up.Close()
	urls := []string{"https://example.com/photo"}
	for _, tc := range []struct {
		name      string
		scope     RecordScope
		allowance int64
	}{
		{"other_store", RecordScope{uuid.New(), a.SourceID}, 100},
		{"other_source", RecordScope{a.StoreID, uuid.New()}, 100},
		{"free_plan", scope, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issuer := i
			issuer.Quota = func(context.Context, uuid.UUID) (int64, error) { return tc.allowance, nil }
			p := NewImportPhotos(issuer, tc.scope)
			p.transport = importPhotoTestTransport(up)
			if ws := p.ingest(t.Context(), scope, a.ReviewID, urls); len(ws) == 0 || requests.Load() != 0 {
				t.Fatalf("warning=%v requests=%d", ws, requests.Load())
			}
		})
	}
}

func TestImportPhotoBoundsAndRedirects(t *testing.T) {
	var finish atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "" {
			t.Error("forwarded original URL to redirect host")
		}
		switch r.URL.Path {
		case "/r1":
			http.Redirect(w, r, "/r2", 302)
		case "/r2":
			http.Redirect(w, r, "/r3", 302)
		case "/r3":
			http.Redirect(w, r, "/end", 302)
		case "/private":
			http.Redirect(w, r, "https://127.0.0.1/end", 302)
		case "/end":
			finish.Add(1)
			w.Write([]byte("\x89PNG\r\n\x1a\n"))
		case "/large":
			w.(http.Flusher).Flush()
			_, _ = w.Write(bytes.Repeat([]byte{1}, model.MaxPhotoBytes+1))
		default:
			t.Errorf("unexpected origin path: %s", r.URL.Path)
		}
	}))
	defer up.Close()
	p := ImportPhotos{transport: importPhotoTestTransport(up)}
	for _, path := range []string{"/r1?private-link", "/private", "/large"} {
		_, _, err := p.fetch(t.Context(), "https://example.com"+path, model.MaxPhotoBytes)
		if err == nil || finish.Load() != 0 || path == "/private" && !errors.Is(err, publichttp.ErrUnsafe) || path == "/large" && !errors.Is(err, model.ErrInvalidMedia) {
			t.Fatalf("%s err=%v final GETs=%d", path, err, finish.Load())
		}
	}
	if _, mime, err := p.fetch(t.Context(), "https://example.com/r2?private-link", model.MaxPhotoBytes); err != nil || mime != "image/png" || finish.Load() != 1 {
		t.Fatalf("two redirects: %s err=%v final GETs=%d", mime, err, finish.Load())
	}
}

func TestImportPhotoRevokedDuringGETNeverStages(t *testing.T) {
	i, a, _ := reviewUploadFixture(t)
	scope := RecordScope{a.StoreID, a.SourceID}
	var gets, puts atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		if _, err := i.DB.Exec(r.Context(), `UPDATE commerce.review_records SET status='trash' WHERE id=$1`, a.ReviewID); err != nil {
			t.Error(err)
		}
		w.Write([]byte("\x89PNG\r\n\x1a\n"))
	}))
	defer up.Close()
	stage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { puts.Add(1); w.WriteHeader(403) }))
	defer stage.Close()
	i.Stage.Endpoint, i.Stage.HTTP = stage.URL, stage.Client()
	p := NewImportPhotos(i, scope)
	p.transport = importPhotoTestTransport(up)
	warnings := p.ingest(t.Context(), scope, a.ReviewID, []string{"https://example.com/photo"})
	if len(warnings) != 1 || gets.Load() != 1 || puts.Load() != 0 {
		t.Fatalf("revocation: %v, gets=%d puts=%d", warnings, gets.Load(), puts.Load())
	}
}

func TestImportPhotoStagingRedirectDoesNotQueueOrForwardCapability(t *testing.T) {
	i, a, _ := reviewUploadFixture(t)
	scope := RecordScope{a.StoreID, a.SourceID}
	var gets, puts atomic.Int32
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("staging PUT was redirected to photo origin")
		}
		gets.Add(1)
		w.Write([]byte("\x89PNG\r\n\x1a\n"))
	}))
	defer up.Close()
	stage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		puts.Add(1)
		http.Redirect(w, r, up.URL+r.URL.RequestURI(), 307)
	}))
	defer stage.Close()
	i.Stage.Endpoint, i.Stage.HTTP = stage.URL, stage.Client()
	p := NewImportPhotos(i, scope)
	p.transport = importPhotoTestTransport(up)
	ws := p.ingest(t.Context(), scope, a.ReviewID, []string{"https://example.com/photo?secret=sensitive"})
	if len(ws) != 1 || strings.Contains(ws[0], "sensitive") || strings.Contains(ws[0], "X-Amz") || gets.Load() != 1 || puts.Load() != 1 {
		t.Fatalf("staging failure: warnings=%v gets=%d puts=%d", ws, gets.Load(), puts.Load())
	}
	var state string
	var approved int64
	err := i.DB.QueryRow(t.Context(), `SELECT state,approved_version FROM commerce.review_media_uploads WHERE source_id=$1 AND review_id=$2`, scope.Source, a.ReviewID).Scan(&state, &approved)
	if err != nil || state != "reserved" || approved != 0 {
		t.Fatalf("failed stage can be published: state=%s approved=%d err=%v", state, approved, err)
	}
}
