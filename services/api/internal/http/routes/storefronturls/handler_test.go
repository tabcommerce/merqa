package storefronturls

import (
	"context"
	"encoding/json"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"net/http/httptest"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/storefronturls"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestStorefrontURLSettingsHTTP(t *testing.T) {
	db := pgtest.Pool(t)
	store, user := pgtest.Store(t, db), uuid.New()
	// The store has no connection row; its redirects sit under its own source.
	editor := module.RedirectEditor{DB: db, Routes: func(_ context.Context, _ pgx.Tx, scope module.RedirectScope, paths []string) (map[string]module.RouteUse, error) {
		if scope.StoreID != store || scope.SourceID != nativesource.ID(store) {
			t.Fatal(scope)
		}
		uses := map[string]module.RouteUse{}
		for _, p := range paths {
			uses[p] = module.RouteVacant
		}
		return uses, nil
	}}
	var recorded int
	r := chi.NewRouter()
	NewHandler(module.New(module.Deps{Editor: editor, Record: func(_ context.Context, a audit.Actor, _ audit.Write, err error) {
		if a.StoreID != store || a.UserID != user || err != nil {
			t.Fatal(a, err)
		}
		recorded++
	}})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	request := func(method, path, body string, auth bool, want int) module.Snapshot {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/storefront-urls"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req = req.WithContext(identity.WithStore(req.Context(), user, store))
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		var response struct{ Data module.Snapshot }
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
		}
		return response.Data
	}
	request("GET", "", "", false, 401)
	snap := request("GET", "", "", true, 200)
	write := func(action, fields string) {
		t.Helper()
		body := `{"expected_version":"` + snap.Version + `","idempotency_key":"` + uuid.NewString() + `",` + fields + `}`
		snap = request("POST", "/"+action, body, true, 200)
	}
	write("save", `"mode":"shopify"`)
	write("import", `"rows":[{"source":"/a","target":"https://example.com/b"},{"source":"bad","target":"/c"}]`)
	if snap.Import == nil || snap.Import.Created != 1 || len(snap.Import.Failed) != 1 {
		t.Fatalf("import %+v", snap.Import)
	}
	id := snap.Redirects[0].ID
	got := request("GET", "?first=250&query=%2Fa&id="+id, "", true, 200)
	if len(got.Redirects) != 1 || got.Redirects[0].ID != id {
		t.Fatal(got)
	}
	request("GET", "?first=251", "", true, 422)
	write("update", `"id":"`+id+`","source":"/a","target":"/new"`)
	if snap.Redirects[0].Target != "/new" {
		t.Fatal(snap)
	}
	write("delete", `"ids":["`+id+`"]`)
	if len(snap.Redirects) != 0 || recorded != 4 {
		t.Fatal(snap, recorded)
	}
	request("POST", "/unknown", `{"expected_version":"`+snap.Version+`","idempotency_key":"fixture-command-1234"}`, true, 422)
}
