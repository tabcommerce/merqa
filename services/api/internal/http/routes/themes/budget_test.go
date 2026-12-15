package themes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/themes"
	"tabcommerce.io/platform/assetstore"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest"
)

func TestWriteBudgetHTTPResponse(t *testing.T) {
	pool := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, pool)
	svc := themes.New(themes.Deps{DB: pool, ContentObjects: assetstore.NewDirectoryThemeObjects(t.TempDir()), Assets: assetstore.Dir{Root: t.TempDir()}})
	th, err := svc.InstallStarter(t.Context(), store, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE theme_write_limits SET objects_used=20000 WHERE true`); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	req := httptest.NewRequest(http.MethodPut, "/api/v1/themes/"+th.ID.String()+"/files", strings.NewReader(`{"files":[{"path":"snippets/budget.liquid","content":"budget","expected_sha256":""}]}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var envelope platformhttp.ErrorEnvelope
	seconds, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if rec.Code != 429 || err != nil || seconds < 1 || seconds > 86400 || json.Unmarshal(rec.Body.Bytes(), &envelope) != nil || envelope.Error.Code != "theme_object_write_limit" || len(envelope.Error.Details) != 1 || envelope.Error.Details[0].Details["retry_after"] != float64(seconds) {
		t.Fatalf("status %d header %q body %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
}
