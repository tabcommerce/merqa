package media

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	storefrontmedia "tabcommerce.io/storefront/media"
)

func TestLibraryReplayConflictAndSharedBodyDeletion(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db, Root: t.TempDir()}
	ctx := t.Context()
	file := FileBlob{Body: []byte("validated file bytes")}
	save := func(intent string, blob FileBlob) (int64, error) {
		return l.storeBlob(ctx, store, "file.pdf", "application/pdf", intent, blob)
	}
	id, err := save("same-key", file)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := save("same-key", file)
	if err != nil || replay != id {
		t.Fatalf("replay %d: %v", replay, err)
	}
	if _, err := save("same-key", FileBlob{Body: []byte("different")}); err == nil {
		t.Fatal("conflicting retry succeeded")
	}
	other, err := save("second-key", file)
	if err != nil || other == id {
		t.Fatalf("second upload %d: %v", other, err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(file.Body))
	want := filepath.Join(l.Root, store.String(), hash, "file.pdf")
	var href, key string
	if err = db.QueryRow(ctx, `SELECT url,storage_key FROM commerce.media_files WHERE id=$1`, id).Scan(&href, &key); err != nil || href != "/media/"+hash+"/file.pdf" || key != "media/"+store.String()+"/"+hash+"/file.pdf" {
		t.Fatalf("metadata %s %s: %v", href, key, err)
	}
	if err = l.Delete(ctx, store, id, "1"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(want); err != nil || string(data) != string(file.Body) {
		t.Fatalf("shared body %v", err)
	}
	if err = l.Delete(ctx, store, other, "1"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(want); !os.IsNotExist(err) {
		t.Fatalf("deleted body: %v", err)
	}
}

func TestConfiguredR2IsAuthoritativeAndCDNMatchesStorageKey(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	var objectPath string
	failed := false
	deletes := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("unsigned object request")
		}
		if failed {
			w.WriteHeader(503)
			return
		}
		switch r.Method {
		case "PUT":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "example" || r.Header.Get("If-None-Match") != "*" {
				t.Error("invalid immutable upload")
			}
			objectPath = r.URL.Path
		case "GET":
			if r.URL.Path != objectPath {
				t.Error(r.URL.Path)
			}
			_, _ = io.WriteString(w, "example")
		case "DELETE":
			if r.URL.Path != objectPath {
				t.Error(r.URL.Path)
			}
			deletes++
		default:
			t.Error(r.Method)
		}
	}))
	defer server.Close()
	l := Library{DB: db, PublicBase: "https://cdn.example.test", Objects: &assetstore.R2{Endpoint: server.URL, Bucket: "public", AccessKeyID: "test", SecretAccessKey: "test-secret", HTTP: server.Client()}}
	file := FileBlob{Body: []byte("example")}
	id, err := l.storeBlob(t.Context(), store, "Café.pdf", "application/pdf", "first-intent", file)
	if err != nil {
		t.Fatal(err)
	}
	var key, href string
	if err = db.QueryRow(t.Context(), `SELECT storage_key,url FROM commerce.media_files WHERE id=$1`, id).Scan(&key, &href); err != nil || objectPath != "/public/"+key || href != l.PublicBase+"/"+key {
		t.Fatal(key, href, objectPath, err)
	}
	read := httptest.NewRecorder()
	storefrontmedia.Handler(db, "", l.Objects).ServeHTTP(read, httptest.NewRequest("GET", href, nil))
	if read.Code != 200 || read.Body.String() != "example" {
		t.Fatalf("public object read: %d %q", read.Code, read.Body.String())
	}
	failed = true
	if _, err = l.storeBlob(t.Context(), store, "failed.pdf", "application/pdf", "failed-intent", file); err == nil {
		t.Fatal("failed R2 write accepted")
	}
	var n int
	if err = db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.media_files WHERE true`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err = l.Delete(t.Context(), store, id, "1"); err == nil {
		t.Fatal("failed remote delete reported success")
	}
	failed = false
	if err = l.Delete(t.Context(), store, id, "1"); err != nil || deletes != 1 {
		t.Fatal(deletes, err)
	}
}

func TestUploadedJPEGServedOnStorefront(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	root := t.TempDir()
	l := Library{DB: db, Root: filepath.Join(root, "media")}
	var body bytes.Buffer
	if err := jpeg.Encode(&body, image.NewGray(image.Rect(0, 0, 3, 2)), nil); err != nil {
		t.Fatal(err)
	}
	id, err := l.Upload(t.Context(), store, "Product 1.jpg", "image/jpeg", "upload", body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	var href string
	if err = db.QueryRow(t.Context(), "SELECT url FROM commerce.media_files WHERE id=$1", id).Scan(&href); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	storefrontmedia.Handler(db, root, nil).ServeHTTP(w, httptest.NewRequest("GET", href, nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("ETag") == "" || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatal(w.Result(), w.Body.String())
	}

	if _, err := jpeg.Decode(w.Body); err != nil {
		t.Fatal(err)
	}
	missing := httptest.NewRecorder()
	storefrontmedia.Handler(db, root, nil).ServeHTTP(missing, httptest.NewRequest("GET", href+"x", nil))
	if missing.Code != 404 {
		t.Fatal(missing.Code)
	}
}
