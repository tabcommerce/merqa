package customdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/api/internal/modules/developer"
	"tabcommerce.io/platform/pgtest"
)

// The local editor's Custom Data reads need a developer grant; without one
// nothing reaches the store, and there is no developer write.
func TestDeveloperCustomDataNeedsGrant(t *testing.T) {
	pool := pgtest.Pool(t)
	auth := developer.New(developer.Deps{DB: pool, Now: time.Now})
	router := chi.NewRouter()
	NewHandler(nil).WithDeveloper(auth).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	for _, path := range []string{"/definitions", "/definitions/5", "/fields?owner_type=shop", "/entries?definition_id=5", "/entries/7"} {
		for _, bearer := range []string{"", "Bearer short", "Bearer " + "x123456789012345678901234567890123456789012"} {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/developer/custom-data"+path, nil)
			if bearer != "" {
				r.Header.Set("Authorization", bearer)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r) // a nil service would panic if reached
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s with %q: %d", path, bearer, w.Code)
			}
		}
	}
	// A live grant reaches the grant's store, for each read.
	ctx := context.Background()
	store := pgtest.Store(t, pool)
	// A verified user signs in on an instance without account mail.
	ac := accounts.New(accounts.Deps{DB: pool, Now: time.Now})
	addr := uuid.NewString() + "@example.test"
	hash, err := accounts.HashPassword("test-only-password")
	if err == nil {
		_, err = pool.Exec(ctx, `INSERT INTO users(email,name,password_hash,email_verified_at) VALUES($1,$2,$3,now())`, addr, "Custom data test", hash)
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
	granting := developer.New(developer.Deps{DB: pool, Now: func() time.Time { return now }})
	grant, err := granting.Start(ctx, "Custom data test", []string{"theme.read"})
	if err != nil {
		t.Fatal(err)
	}
	if err = granting.Decide(ctx, user.ID, store, grant.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	token, err := granting.Poll(ctx, grant.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	service := customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: pool, CursorRoot: "test"}})
	authorized := chi.NewRouter()
	NewHandler(service).WithDeveloper(granting).Register(humachi.New(authorized, huma.DefaultConfig("test", "1")))
	for _, path := range []string{"/definitions", "/definitions/5", "/fields?owner_type=shop", "/entries?definition_id=5", "/entries/7"} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/developer/custom-data"+path, nil)
		r.Header.Set("Authorization", "Bearer "+token.AccessToken)
		w := httptest.NewRecorder()
		authorized.ServeHTTP(w, r)
		want := 200
		if path == "/definitions/5" || path == "/entries/7" || path == "/entries?definition_id=5" {
			want = 404
		}
		if w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete} {
		r := httptest.NewRequest(method, "/api/v1/developer/custom-data/entries/7", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusNotFound {
			t.Errorf("%s entry: %d", method, w.Code)
		}
	}
}
