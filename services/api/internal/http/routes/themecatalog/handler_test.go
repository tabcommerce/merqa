package themecatalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/themecatalog"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/externalapp"
	"tabcommerce.io/platform/pgtest"
)

func TestCatalogLanguage(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	access := accounts.Access{UserID: uuid.New(), StoreID: pgtest.Store(t, db), Role: "owner"}
	entry := externalapp.DirectoryTheme{ID: uuid.New(), Description: map[string]string{"en": "Design", "fr": "Conception", "de": "Entwurf"}, Release: externalapp.DirectoryRelease{Notes: map[string]string{"en": "New", "de": "Neu"}}}
	dir := themecatalog.New(func(context.Context) (int64, []externalapp.DirectoryTheme, bool) {
		return 1, []externalapp.DirectoryTheme{entry}, true
	})
	router := chi.NewRouter()
	router.Use(identity.Middleware(func(context.Context, string, uuid.UUID) (accounts.Access, error) { return access, nil }, false))
	h := Handler{Service: themes.New(themes.Deps{DB: db, Catalog: dir, CatalogEnabled: true, ContentObjects: assetstore.NewDirectoryThemeObjects(t.TempDir())})}
	h.Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	for _, tc := range []struct{ locale, path, description, notes string }{
		{"fr", "", "Conception", "New"},
		{"", "/" + entry.ID.String(), "Entwurf", "Neu"},
		{"es", "", "Design", "New"},
	} {
		access.Locale = tc.locale
		req := httptest.NewRequest(http.MethodGet, "/api/v1/theme-catalog"+tc.path, nil)
		req.AddCookie(&http.Cookie{Name: identity.SessionCookieName(false), Value: "session"})
		req.Header.Set("Accept-Language", "en;q=0.4, de-AT")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"description":"`+tc.description+`"`) || !strings.Contains(w.Body.String(), `"notes":"`+tc.notes+`"`) {
			t.Errorf("locale %q: %d %s", tc.locale, w.Code, w.Body)
		}
	}
}

func TestCatalogCover(t *testing.T) {
	var cover bytes.Buffer
	if err := png.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/image" || r.Header.Get("Cookie")+r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected outbound request %v", r)
		}
		_, _ = w.Write(cover.Bytes())
	}))
	defer upstream.Close()
	sum := fmt.Sprintf("%x", sha256.Sum256(cover.Bytes()))
	entry := externalapp.DirectoryTheme{ID: uuid.New(), Cover: externalapp.DirectoryFile{URL: upstream.URL + "/image", Size: int64(cover.Len()), SHA256: sum, MediaType: "image/png"}}
	dir := themecatalog.New(func(context.Context) (int64, []externalapp.DirectoryTheme, bool) {
		return 1, []externalapp.DirectoryTheme{entry}, true
	})
	dir.HTTP = upstream.Client()
	router := chi.NewRouter()
	access := accounts.Access{UserID: uuid.New(), StoreID: uuid.New(), Role: "staff"}
	router.Use(identity.Middleware(func(context.Context, string, uuid.UUID) (accounts.Access, error) { return access, nil }, false))
	h := Handler{Service: themes.New(themes.Deps{Catalog: dir, CatalogEnabled: true})}
	h.Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	get := func(path string, session bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if session {
			req.AddCookie(&http.Cookie{Name: identity.SessionCookieName(false), Value: "session"})
			req.Header.Set("Authorization", "private")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Errorf("%s: got %d %q, want %d", path, w.Code, w.Body, status)
		}
		return w
	}
	const root = "/api/v1/theme-catalog"
	detail := root + "/" + entry.ID.String()
	path := detail + "/cover/" + sum
	for _, url := range []string{root, detail} {
		w := get(url, true, 200)
		if !strings.Contains(w.Body.String(), `"image_url":"`+path+`"`) || strings.Contains(w.Body.String(), upstream.URL) {
			t.Errorf("cover in %s", w.Body)
		}
	}
	get(path, false, 401)
	get(root+"/"+uuid.NewString()+"/cover/"+sum, true, 404)
	get(detail+"/cover/"+strings.Repeat("0", 64), true, 404)
	if calls.Load() != 0 {
		t.Fatal("unexpected download")
	}
	w := get(path, true, 200)
	if !bytes.Equal(w.Body.Bytes(), cover.Bytes()) || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("ETag") != `"`+sum+`"` || w.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("bad cover %v %q", w.Header(), w.Body)
	}
	entry.Cover.MediaType = "image/jpeg"
	get(path, true, 503)
	entry.Cover.MediaType = "image/png"
	entry.Cover.Size++
	get(path, true, 503)
	entry.Cover.Size--
	entry.Cover.SHA256 = strings.Repeat("0", 64)
	w = get(detail+"/cover/"+entry.Cover.SHA256, true, 503)
	if bytes.Contains(w.Body.Bytes(), cover.Bytes()) {
		t.Fatal("served unverified bytes")
	}
	entry.Cover = externalapp.DirectoryFile{}
	get(path, true, 404)
}
