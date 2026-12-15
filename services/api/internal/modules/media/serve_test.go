package media

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

// N-1: a local-volume upload keeps a relative /media/ address, which the Admin console loads from
// its own host. The Admin serves it to signed-in members, sandboxed, whatever the storefront's password.
func TestAdminServesLocalUploadsToMembersOnly(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	l := Library{DB: db, Root: filepath.Join(t.TempDir(), "media")}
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
	member := l.AdminFiles(func(context.Context) bool { return true })
	w := httptest.NewRecorder()
	member.ServeHTTP(w, httptest.NewRequest("GET", href, nil))
	h := w.Header()
	if w.Code != 200 || h.Get("Content-Type") != "image/jpeg" || h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatal(w.Result(), w.Body.String())
	}
	if _, err := jpeg.Decode(w.Body); err != nil {
		t.Fatal(err)
	}
	again := httptest.NewRequest("GET", href, nil)
	again.Header.Set("If-None-Match", h.Get("ETag"))
	w = httptest.NewRecorder()
	if member.ServeHTTP(w, again); w.Code != 304 {
		t.Fatal("revalidation", w.Code)
	}
	for path, code := range map[string]int{href + "x": 404, "/media/abc/file.jpg": 404, "/media/" + href[7:71] + "/../x": 404} {
		w = httptest.NewRecorder()
		if member.ServeHTTP(w, httptest.NewRequest("GET", path, nil)); w.Code != code || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
	w = httptest.NewRecorder()
	if member.ServeHTTP(w, httptest.NewRequest("POST", href, nil)); w.Code != 405 {
		t.Error("POST", w.Code)
	}
	anonymous := l.AdminFiles(func(context.Context) bool { return false })
	w = httptest.NewRecorder()
	if anonymous.ServeHTTP(w, httptest.NewRequest("GET", href, nil)); w.Code != 401 || w.Body.Len() > 20 {
		t.Fatal("anonymous", w.Code, w.Body.String())
	}
}
