package products

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/platform/pgtest"
)

type discoveryAudit struct{}

func (discoveryAudit) Record(context.Context, audit.Actor, audit.Write, error) {}
func TestDiscoveryIdentityAndValidation(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	svc := module.New(module.Deps{DB: db, Audit: discoveryAudit{}})
	initial, err := svc.Discovery(t.Context(), store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(t.Context(), `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Tee','tee','simple','active')`); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	request := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if r := request("GET", "/api/v1/products/discovery", "", false); r.Code != 401 {
		t.Fatalf("unauthenticated: %d %s", r.Code, r.Body.String())
	}
	if r := request("GET", "/api/v1/products/discovery/recommendations", "", false); r.Code != 401 {
		t.Fatalf("unauthenticated recommendations list: %d %s", r.Code, r.Body.String())
	}
	valid := `{"filters":[{"key":"availability","label":""}],"boosts":[],"expected_version":"` + initial.Version + `"}`
	invalid := []string{
		`{"filters":null,"boosts":[],"expected_version":"bad"}`,
		`{"synonyms":[],"filters":[],"boosts":[],"expected_version":"` + initial.Version + `"}`,
		`{"filters":[{"key":"price","label":""},{"key":"price","label":"Cost"}],"boosts":[],"expected_version":"` + initial.Version + `"}`,
		strings.Replace(valid, `"boosts":[]`, `"boosts":[{"locale":"","query":"shoe","product_ids":[0]}]`, 1),
		strings.Replace(valid, `"boosts":[]`, `"boosts":[{"locale":"","query":"shoe","product_ids":[]}]`, 1),
		strings.Replace(valid, `"filters":[`, `"store_id":"other","filters":[`, 1),
	}
	for _, body := range invalid {
		if r := request("PUT", "/api/v1/products/discovery", body, true); r.Code != 422 {
			t.Fatalf("invalid input %s: %d %s", body, r.Code, r.Body.String())
		}
	}
	unchanged, err := svc.Discovery(t.Context(), store)
	if err != nil || unchanged.Version != initial.Version {
		t.Fatal(unchanged, err)
	}
	if r := request("PUT", "/api/v1/products/discovery", valid, true); r.Code != 200 {
		t.Fatalf("save: %d %s", r.Code, r.Body.String())
	}
	if r := request("GET", "/api/v1/products/discovery", "", true); r.Code != 200 {
		t.Fatalf("get: %d %s", r.Code, r.Body.String())
	}
	if r := request("GET", "/api/v1/products/discovery/recommendations?page=1&per_page=20&search=tee", "", true); r.Code != 200 || !strings.Contains(r.Body.String(), `"title":"Tee"`) {
		t.Fatalf("recommendations list: %d %s", r.Code, r.Body.String())
	}
}
