package resources

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/api/internal/modules/media"
	"tabcommerce.io/api/internal/modules/resources"
	"tabcommerce.io/platform/pgtest"
)

// The local editor's resource operations need a live developer grant and
// read only the grant's own store.
func TestDeveloperResourcesNeedGrant(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	// A verified user signs in on an instance without account mail.
	ac := accounts.New(accounts.Deps{DB: pool, Now: time.Now})
	addr := uuid.NewString() + "@example.test"
	hash, err := accounts.HashPassword("test-only-password")
	if err == nil {
		_, err = pool.Exec(ctx, `INSERT INTO users(email,name,password_hash,email_verified_at) VALUES($1,$2,$3,now())`, addr, "Resources test", hash)
	}
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := ac.SignIn(ctx, addr, "test-only-password")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID) })
	if _, err = pool.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	auth := developer.New(developer.Deps{DB: pool, Now: func() time.Time { return now }})
	grant, err := auth.Start(ctx, "Resources test", []string{"theme.read", "theme.write"})
	if err != nil {
		t.Fatal(err)
	}
	if err = auth.Decide(ctx, user.ID, store, grant.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	token, err := auth.Poll(ctx, grant.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}

	other := pgtest.IsolatedPool(t)
	if _, err := other.Exec(t.Context(), `INSERT INTO commerce.media_files(id,name,mime_type) VALUES(12,'other logo','image/png')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO commerce.media_files(id,name,mime_type) VALUES(12,'my logo','image/png')`); err != nil {
		t.Fatal(err)
	}
	service := resources.New(resources.Deps{DB: pool, Library: &media.Library{DB: pool, Root: t.TempDir()}})
	router := chi.NewRouter()
	NewHandler(service).WithDeveloper(auth).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	call := func(method, path, body, bearer string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	lookup := `{"refs":[{"kind":"image","id":"12"}]}`
	for _, bearer := range []string{"", "not-a-token"} {
		if w := call(http.MethodGet, "/api/v1/developer/resources?kind=image", "", bearer); w.Code != http.StatusUnauthorized {
			t.Fatalf("search with %q: %d", bearer, w.Code)
		}
		if w := call(http.MethodPost, "/api/v1/developer/resources/lookup", lookup, bearer); w.Code != http.StatusUnauthorized {
			t.Fatalf("lookup with %q: %d", bearer, w.Code)
		}
	}
	for _, w := range []*httptest.ResponseRecorder{call(http.MethodGet, "/api/v1/developer/resources?kind=image&q=logo", "", token.AccessToken), call(http.MethodPost, "/api/v1/developer/resources/lookup", lookup, token.AccessToken)} {
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(w.Body.String(), "my logo") || strings.Contains(w.Body.String(), "other logo") {
			t.Fatalf("picker: %d %s", w.Code, w.Body.String())
		}
	}
	// Uploading needs theme.write: a read-only grant is refused before the store is asked.
	readOnly, err := auth.Start(ctx, "Read only", []string{"theme.read"})
	if err != nil {
		t.Fatal(err)
	}
	if err = auth.Decide(ctx, user.ID, store, readOnly.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	readToken, err := auth.Poll(ctx, readOnly.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	upload := func(bearer string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, _ := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="dot.png"`}, "Content-Type": {"image/png"}})
		if err := png.Encode(part, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
			t.Fatal(err)
		}
		form.Close()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/developer/media", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	if w := upload(readToken.AccessToken); w.Code != http.StatusUnauthorized {
		t.Fatalf("read-only upload: %d", w.Code)
	}
	if w := upload(token.AccessToken); w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), "/media/") {
		t.Fatalf("write grant: %d %s", w.Code, w.Body.String())
	}
}
