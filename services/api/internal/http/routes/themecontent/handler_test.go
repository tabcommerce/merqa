package themecontent

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestThemeContentReviewRoutes(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	ctx := context.Background()
	s := themes.New(themes.Deps{DB: pool, Assets: assetstore.Dir{Root: t.TempDir()}})
	th, err := s.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(s).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	peerDB := pgtest.IsolatedPool(t)
	peerID := pgtest.Store(t, peerDB)
	peerRouter := chi.NewRouter()
	NewHandler(themes.New(themes.Deps{DB: peerDB})).Register(humachi.New(peerRouter, huma.DefaultConfig("test", "1")))
	path := "/api/v1/themes/" + th.ID.String() + "/content"
	call := func(method, body string, storeID uuid.UUID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path+"?locale=fr_FR", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if storeID != uuid.Nil {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), storeID))
		}
		rec := httptest.NewRecorder()
		if storeID == peerID {
			peerRouter.ServeHTTP(rec, req)
		} else {
			router.ServeHTTP(rec, req)
		}
		return rec
	}
	if r := call("GET", "", uuid.Nil); r.Code != 401 {
		t.Fatalf("auth: %d", r.Code)
	}
	if r := call("GET", "", peerID); r.Code != 404 {
		t.Fatalf("isolation: %d", r.Code)
	}
	r := call("GET", "", store)
	var read struct {
		Data struct{ Fields []map[string]any }
	}
	if err := json.Unmarshal(r.Body.Bytes(), &read); err != nil || r.Code != 200 {
		t.Fatalf("get: %s %v", r.Body, err)
	}
	f := read.Data.Fields[0]
	if f["status"] != "missing" || f["source_digest"] == nil {
		t.Fatalf("read source/status: %v", f)
	}
	value := map[string]any{"file": f["file"], "section": f["section"], "block": f["block"], "setting": f["setting"], "value": "Traduit"}
	put := func(version string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"locale": "fr_FR", "expected_version": version, "values": []any{value}})
		return call("PUT", string(body), store)
	}
	if r := put(""); r.Code != 422 {
		t.Fatalf("missing digest: %d %s", r.Code, r.Body)
	}
	value["source_digest"] = strings.Repeat("0", 64)
	if r := put(""); r.Code != 409 {
		t.Fatalf("stale source: %d %s", r.Code, r.Body)
	}
	value["source_digest"] = f["source_digest"]
	r = put("")
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"status":"current"`) {
		t.Fatalf("save: %d %s", r.Code, r.Body)
	}
	if r := put(""); r.Code != 409 {
		t.Fatalf("stale version: %d %s", r.Code, r.Body)
	}
}
