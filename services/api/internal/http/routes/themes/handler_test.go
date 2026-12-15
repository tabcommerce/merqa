package themes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/starter"
)

func TestThemeUpdateRoute(t *testing.T) {
	pool := pgtest.Pool(t)
	ctx := context.Background()
	// A later starter build, distinct per run; its release goes after the store.
	files, err := starter.Files()
	if err != nil {
		t.Fatal(err)
	}
	files["snippets/price.liquid"] = append(append([]byte{}, files["snippets/price.liquid"]...), []byte("{% comment %}"+uuid.NewString()+"{% endcomment %}\n")...)
	digest := starter.Digest(files)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM starter_releases WHERE digest = $1`, digest)
	})
	store := pgtest.Store(t, pool)

	deps := themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}}
	live, err := themes.New(deps).InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	deps.Starter = themes.Starter{Version: "2.0.0", Files: files}
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(themes.New(deps)).Register(api)

	call := func(method, path string, authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		if authenticated {
			req = req.WithContext(identity.WithAccess(req.Context(), accounts.Access{UserID: uuid.New(), StoreID: store, Role: "owner", Locale: "fr"}))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	update := "/api/v1/themes/" + live.ID.String() + "/update"

	if rec := call(http.MethodPost, update, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated update: %d", rec.Code)
	}

	rec := call(http.MethodGet, "/api/v1/themes", true)
	var list struct{ Data []Theme }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("list %d: %s", rec.Code, rec.Body.String())
	}
	if len(list.Data) != 1 || deref(list.Data[0].StarterVersion) != starter.Version || deref(list.Data[0].UpdateVersion) != "2.0.0" {
		t.Fatalf("list: %s", rec.Body.String())
	}

	rec = call(http.MethodPost, update, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("update %d: %s", rec.Code, rec.Body.String())
	}
	var out struct{ Data map[string]json.RawMessage }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	var updated Theme
	_ = json.Unmarshal(out.Data["theme"], &updated)
	if updated.Name != "Copie mise à jour de Base" || deref(updated.StarterVersion) != "2.0.0" || updated.UpdateVersion != nil ||
		string(out.Data["from_version"]) != `"`+starter.Version+`"` || string(out.Data["kept_code_edits"]) != "[]" ||
		string(out.Data["dropped_code_edits"]) != "[]" || string(out.Data["reset_customizations"]) != "[]" {
		t.Fatalf("update: %s", rec.Body.String())
	}

	rec = call(http.MethodPost, "/api/v1/themes/"+updated.ID.String()+"/update", true)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "theme_up_to_date") {
		t.Fatalf("up to date: %d %s", rec.Code, rec.Body.String())
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestThemeGenerationRouteIsRemoved(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).Register(api)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/themes/"+uuid.NewString()+"/generate", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("retired theme generation endpoint returned %d", rec.Code)
	}
}

func TestStarterOfferWithoutDirectory(t *testing.T) {
	pool := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, pool)
	ctx := identity.WithStore(t.Context(), uuid.New(), store)
	s := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	router := chi.NewRouter()
	NewHandler(s).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	request := func(method, path, body string) string {
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code >= 300 {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	const capabilities = "/api/v1/themes/capabilities"
	if got := request("GET", capabilities, ""); !strings.Contains(got, `"starter":{"name":"Base","version":"`+starter.Version+`"}`) {
		t.Fatal(got)
	}
	if got := request("POST", "/api/v1/themes", `{"source":"starter"}`); !strings.Contains(got, `"role":"unpublished"`) {
		t.Fatal(got)
	}
	if got := request("GET", capabilities, ""); strings.Contains(got, `"starter":`) {
		t.Fatal(got)
	}
}
