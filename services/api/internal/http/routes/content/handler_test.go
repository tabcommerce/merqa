package content

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/content"
	"tabcommerce.io/platform/pgtest"
)

func TestContentReadUsesVerifiedStoreAndAdminScope(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	if _, err := other.Exec(t.Context(), `INSERT INTO commerce.content_entries(kind,title,status) VALUES ('article','Other article','draft')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.content_entries(kind,title,status) VALUES ('article','My article','draft')`); err != nil {
		t.Fatal(err)
	}
	service := module.New(module.Deps{DB: db})
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(service).Register(api)
	for _, authenticated := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/api/v1/content/articles", nil)
		req.Header.Set("X-Merqa-Store", uuid.NewString())
		if authenticated {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		want := 401
		if authenticated {
			want = 200
		}
		if authenticated && (!strings.Contains(rec.Body.String(), "My article") || strings.Contains(rec.Body.String(), "Other article")) {
			t.Fatal(rec.Body.String())
		}
		if rec.Code != want {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
}
func TestMenuReadUsesVerifiedStoreAndAdminScope(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	if _, err := other.Exec(t.Context(), `INSERT INTO commerce.menus(title) VALUES ('Other menu')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.menus(title) VALUES ('Store menu')`); err != nil {
		t.Fatal(err)
	}
	service := module.New(module.Deps{DB: db})
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(service).Register(api)
	for _, authenticated := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/api/v1/menus", nil)
		req.Header.Set("X-Merqa-Store", uuid.NewString())
		if authenticated {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		want := 401
		if authenticated {
			want = 200
		}
		if authenticated && (!strings.Contains(rec.Body.String(), "Store menu") || strings.Contains(rec.Body.String(), "Other menu")) {
			t.Fatal(rec.Body.String())
		}
		if rec.Code != want {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}

}
func TestContentWriteSchemaRejectsMissingVersionAndInvalidKinds(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).Register(api)
	entry := `{"title":"Title","slug":"","content":"<p>Body</p>","excerpt":"","status":"draft","image_id":0}`
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/api/v1/content/articles", `{"idempotency_key":"abcdefghijklmnop","entry":` + entry + `}`, 401},
		{"POST", "/api/v1/content/articles", `{"idempotency_key":"abcdefghijklmnop"}`, 422},
		{"PATCH", "/api/v1/content/pages/7", `{"entry":` + entry + `}`, 422},
		{"PATCH", "/api/v1/content/pages/7", `{"expected_version":"hash","entry":` + entry + `}`, 401},
		{"DELETE", "/api/v1/content/brands/7", "", 422},
		{"GET", "/api/v1/content/users", "", 422},
		{"GET", "/api/v1/content/articles?per_page=1000", "", 422},
		{"GET", "/api/v1/content/blogs", "", 401},
		{"PATCH", "/api/v1/menus/9", `{"entry":{"title":"Menu","slug":"menu","items":[]}}`, 422},
		{"PATCH", "/api/v1/menus/9", `{"expected_version":"hash","entry":{"title":"Menu","slug":"menu","items":[]}}`, 401},
		{"DELETE", "/api/v1/menus/9", "", 422},
		{"POST", "/api/v1/menus", `{"entry":{"title":"Menu","slug":"menu","items":[]}}`, 422},
		{"PATCH", "/api/v1/blog", `{"page_id":2,"home_page_id":3}`, 422},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s: %d, %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}

func TestContentSEOFieldsAreValidatedAndPassedThrough(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.content_entries(kind,id,title,status) VALUES('page',7,'About','publish')`); err != nil {
		t.Fatal(err)
	}
	service := module.New(module.Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: slog.Default()})})
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(identity.WithStore(r.Context(), uuid.New(), store)))
		})
	})
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(service).Register(api)
	version := "1"
	patch := func(seo string) (int, string) {
		body := `{"expected_version":"` + version + `","entry":{"title":"About","slug":"about","content":"","excerpt":"","status":"publish","image_id":0` + seo + `}}`
		r := httptest.NewRequest("PATCH", "/api/v1/content/pages/7", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	for name, seo := range map[string]string{
		"title over 70":          `,"seo_title":"` + strings.Repeat("é", 71) + `"`,
		"description over 320":   `,"seo_description":"` + strings.Repeat("a", 321) + `"`,
		"multi-line description": `,"seo_description":"one\ntwo"`,
		"control character":      `,"seo_title":"tab\there"`,
	} {
		if code, body := patch(seo); code != 422 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	code, body := patch(`,"seo_title":"` + strings.Repeat("é", 70) + `","seo_description":"` + strings.Repeat("a", 320) + `"`)
	if code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	var out struct {
		Data struct {
			SEOTitle       string `json:"seo_title"`
			SEODescription string `json:"seo_description"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Data.SEOTitle != strings.Repeat("é", 70) || out.Data.SEODescription != strings.Repeat("a", 320) {
		t.Fatalf("stored SEO not returned: %s", body)
	}
	version = "2"
	code, body = patch(`,"seo_title":""`)
	if err := json.Unmarshal([]byte(body), &out); code != 200 || err != nil || out.Data.SEOTitle != "" || out.Data.SEODescription != strings.Repeat("a", 320) {
		t.Fatalf("clear and retain: %d %s", code, body)
	}
}

// Bridge owns the existing selection and validates whether an oversized imported
// collection is being retained or reduced. A static request cap cannot do that.
func TestConvertedCollectionSelectionReachesBusinessValidation(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).Register(api)
	ids := make([]int64, 5001)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	body, err := json.Marshal(map[string]any{"expected_version": "v1", "entry": map[string]any{
		"title": "Imported", "slug": "imported", "content": "", "excerpt": "", "status": "publish", "image_id": 0,
		"collection": map[string]any{"mode": "manual", "storefront_visible": true, "product_ids": ids, "sources": []any{map[string]any{"product_ids": ids, "excluded_product_ids": []int64{}}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("PATCH", "/api/v1/content/collections/7", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected identity guard after schema validation, got %d", w.Code)
	}
}

func TestCategoryConditionIsRefusedBySchema(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).Register(api)
	body := `{"expected_version":"v1","entry":{"title":"Audio","slug":"audio","content":"","excerpt":"","status":"publish","image_id":0,"collection":{"mode":"automated","storefront_visible":true,"product_ids":[],"rules":{"match":"all","conditions":[{"field":"category_tree","operator":"eq","value":"123"}]}}}}`
	r := httptest.NewRequest("PATCH", "/api/v1/content/collections/7", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a category condition passed schema validation: %d %s", w.Code, w.Body.String())
	}
}
