package products

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/platform/pgtest"
)

func TestQueryScopeValidationAndEmptySelection(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	other := pgtest.IsolatedPool(t)
	if _, err := other.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(33,'Foreign','c','active','simple')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(11,'Excluded','a','active','simple'), (33,'Shirt','b','active','simple')`); err != nil {
		t.Fatal(err)
	}
	svc := module.New(module.Deps{DB: db})
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	request := func(body string, authed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/products/query", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authed {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	valid := `{"page":1,"per_page":25,"q":"","sort":"title_asc","exclude_ids":[11,22]}`
	if rec := request(valid, false); rec.Code != 401 {
		t.Fatalf("unverified store: %d", rec.Code)
	}
	for _, body := range []string{strings.Replace(valid, `"title_asc"`, `"bad"`, 1), strings.Replace(valid, `"exclude_ids":[11,22]`, `"include_ids":[0]`, 1), strings.Replace(valid, `[11,22]`, `[-1]`, 1)} {
		if rec := request(body, true); rec.Code != 422 {
			t.Fatalf("invalid request: %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := request(strings.Replace(valid, `"exclude_ids":[11,22]`, `"include_ids":[]`, 1), true); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"nodes":[]`) {
		t.Fatalf("empty include: %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(valid, true); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Shirt") || strings.Contains(rec.Body.String(), "Foreign") || strings.Contains(rec.Body.String(), "Excluded") {
		t.Fatalf("valid scope: %d %s", rec.Code, rec.Body.String())
	}
}
