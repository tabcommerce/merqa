package translations

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/translations"
	"tabcommerce.io/platform/pgtest"
)

func TestUnsupportedNativeTranslationRoutes(t *testing.T) {
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{Audit: audit.New(audit.Deps{DB: pgtest.Pool(t), Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	store := pgtest.Store(t, pgtest.Pool(t))
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/v1/translations/product/7", "", 422},
		{"GET", "/api/v1/translations/order/7?locale=fr_FR", "", 422},
		{"GET", "/api/v1/translations/product/7?locale=fr_FR", "", 503},
		{"PUT", "/api/v1/translations/product/7", `{"locale":"fr_FR","expected_version":"v1","values":{"title":"Chemise"}}`, 503},
		{"GET", "/api/v1/translations?object_type=product&locale=fr_FR", "", 503},
		{"GET", "/api/v1/translations/export?object_type=page&locale=fr_FR", "", 503},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(identity.WithStore(req.Context(), uuid.New(), store)))
		if rec.Code != tc.status || (tc.status == 503 && !strings.Contains(rec.Body.String(), `"code":"capability_unavailable"`)) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
}
func TestTranslationCSVBodyAllowsJSONEscaping(t *testing.T) {
	source := strings.Repeat(`"`, 900000)
	csv, err := module.EncodeCSV([]module.CSVRow{{ObjectType: "product", ObjectID: "7", Locale: "fr_FR", Field: "description", Source: source, SourceDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(source))), Version: strings.Repeat("a", 64), Action: "set"}})
	if err != nil || len(csv) > module.MaxCSVBytes {
		t.Fatalf("invalid fixture size %d: %v", len(csv), err)
	}
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	for _, tc := range []struct {
		csv  string
		want int
	}{{csv, 503}, {strings.Repeat("x", module.MaxCSVBytes+1), 422}} {
		body, _ := json.Marshal(map[string]any{"csv": tc.csv, "object_type": "product", "locale": "fr_FR", "mode": "fill_missing", "apply": false})
		req := httptest.NewRequest("POST", "/api/v1/translations/transfer", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), uuid.New()))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("CSV bytes=%d JSON bytes=%d: want %d, got %d", len(tc.csv), len(body), tc.want, rec.Code)
		}
	}
}
