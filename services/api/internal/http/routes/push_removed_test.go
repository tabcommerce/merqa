package routes_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"gopkg.in/yaml.v2"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/http/openapi"
)

// The Google and Meta push channels are deleted (docs/plan/2026-11-30-product-feeds-1-push-removal.md):
// no /api/v1/channels operation is registered or exported, and their former addresses, the two OAuth
// callbacks included, answer 404. The documentation registry has no services, so a handler reached
// here would panic (500) instead of touching a database.
func TestPushChannelRoutesAreGone(t *testing.T) {
	r := chi.NewRouter()
	r.Use(chimiddleware.Recoverer)
	api := openapi.NewAPI(r, "development", slog.New(slog.DiscardHandler))
	bootstrap.DocumentationRegistry().Register(api)
	for path := range api.OpenAPI().Paths {
		if strings.HasPrefix(path, "/api/v1/channels") {
			t.Errorf("registered push route %s", path)
		}
	}
	committed, err := os.ReadFile("../../../../../packages/contracts/openapi/admin-api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var exported struct{ Paths map[string]any }
	if err := yaml.Unmarshal(committed, &exported); err != nil {
		t.Fatal(err)
	}
	for path := range exported.Paths {
		if strings.HasPrefix(path, "/api/v1/channels") {
			t.Errorf("exported push route %s", path)
		}
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/channels/google"}, {"POST", "/api/v1/channels/google/connect"}, {"GET", "/api/v1/channels/google/callback?state=s&code=c"},
		{"GET", "/api/v1/channels/google/accounts"}, {"PUT", "/api/v1/channels/google/account"}, {"POST", "/api/v1/channels/google/claim"},
		{"POST", "/api/v1/channels/google/resync"}, {"GET", "/api/v1/channels/google/products"}, {"POST", "/api/v1/channels/google/products/retry"},
		{"GET", "/api/v1/channels/google/issues"}, {"DELETE", "/api/v1/channels/google"}, {"GET", "/api/v1/channels/google/tag-manager"},
		{"PUT", "/api/v1/channels/google/tag-manager"}, {"GET", "/api/v1/channels/meta"}, {"POST", "/api/v1/channels/meta/connect"},
		{"GET", "/api/v1/channels/meta/callback?state=s&code=c"}, {"GET", "/api/v1/channels/meta/catalogs"}, {"PUT", "/api/v1/channels/meta/catalog"},
		{"POST", "/api/v1/channels/meta/resync"}, {"DELETE", "/api/v1/channels/meta"}, {"GET", "/api/v1/channels/meta/conversions"},
		{"PUT", "/api/v1/channels/meta/conversions"}, {"DELETE", "/api/v1/channels/meta/conversions"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s answered %d", c.method, c.path, w.Code)
		}
		if w.Code == http.StatusMethodNotAllowed {
			t.Errorf("%s %s still matches a registered path", c.method, c.path)
		}
	}
}
