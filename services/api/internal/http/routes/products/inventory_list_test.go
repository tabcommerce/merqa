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

func TestInventoryListRoute(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.products(title,slug,product_kind,status,sku,manage_stock) SELECT 'Shirt','shirt-'||i,'simple','active','SKU-'||i,true FROM generate_series(1,26) i`); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO commerce.stock_locations(location_id,rank) VALUES(0,0)`,
		`INSERT INTO commerce.stock_owners(owner_id) SELECT id FROM commerce.products WHERE true`,
		`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) SELECT id,0,1 FROM commerce.products WHERE true`,
	} {
		if _, err := db.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	svc := module.New(module.Deps{DB: db})
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	request := func(q string, authed bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/inventory"+q, nil)
		r.Header.Set("X-Merqa-Store", uuid.NewString())
		if authed {
			r = r.WithContext(identity.WithStore(r.Context(), uuid.New(), store))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		return rec
	}
	if r := request("", false); r.Code != 401 {
		t.Fatalf("unauthenticated: %d", r.Code)
	}
	for _, q := range []string{"?page=0", "?per_page=101", "?view=invalid", "?sort=invalid", "?q=" + strings.Repeat("x", 201)} {
		if r := request(q, true); r.Code != 422 {
			t.Fatalf("validation: %d %s", r.Code, r.Body.String())
		}
	}
	q := "?q=SKU&page=2&view=low&sort=quantity_asc"
	r := request(q, true)
	if r.Code != 200 || r.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(r.Body.String(), `"quantity":1`) || !strings.Contains(r.Body.String(), `"total_count":26`) || !strings.Contains(r.Body.String(), `"has_previous_page":true`) || !strings.Contains(r.Body.String(), `"has_next_page":false`) {
		t.Fatalf("list: %d %s", r.Code, r.Body.String())
	}
}

func TestInventoryListLocationFilter(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO commerce.products(id,title,slug,status,product_kind,manage_stock) VALUES(7,'Seven','seven','active','simple',true), (9,'Nine','nine','active','simple',true)`, []any{}},
		{`INSERT INTO commerce.stock_locations(location_id,rank) VALUES(0,0)`, []any{}},
		{`INSERT INTO commerce.stock_locations(location_id,rank) VALUES(12,1)`, []any{}},
		{`INSERT INTO commerce.stock_owners(owner_id) VALUES(7), (9)`, []any{}},
		{`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(7,12,8), (7,0,6), (9,0,2)`, []any{}},
	} {
		if _, err := db.Exec(t.Context(), stmt.q, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	svc := module.New(module.Deps{DB: db})
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	call := func(q string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/inventory"+q, nil)
		r = r.WithContext(identity.WithStore(r.Context(), uuid.New(), store))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		return rec
	}
	var shared int64
	if err := db.QueryRow(t.Context(), `INSERT INTO commerce.products(title,slug,product_kind,status,manage_stock) VALUES('Parent','shared','variable','active',true) RETURNING id`).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.product_variants(product_id,sku,manage_stock) VALUES($1,'INHERITED-RED',false)`, shared); err != nil {
		t.Fatal(err)
	}
	if r := call("?q=inherited-red"); r.Code != 200 || !strings.Contains(r.Body.String(), `"kind":"shared"`) || !strings.Contains(r.Body.String(), `"quantity":null`) || !strings.Contains(r.Body.String(), `"total_count":1`) {
		t.Fatalf("shared search: %d %s", r.Code, r.Body.String())
	}
	if r := call("?location_id=-2"); r.Code != 422 {
		t.Fatalf("expected 422 for location_id=-2, got %d", r.Code)
	}
	if r := call("?location_id=0"); r.Code != 200 || !strings.Contains(r.Body.String(), `"quantity":6`) {
		t.Fatalf("expected 200 for location_id=0, got %d %s", r.Code, r.Body.String())
	}
	if r := call("?location_id=12&per_page=1&sort=quantity_asc&view=low"); r.Code != 200 || !strings.Contains(r.Body.String(), `"total_count":0`) {
		t.Fatalf("zero included in low stock: %d %s", r.Code, r.Body.String())
	}
	if r := call("?location_id=12&per_page=1&sort=quantity_asc&view=outofstock"); r.Code != 200 || !strings.Contains(r.Body.String(), `"id":9`) || !strings.Contains(r.Body.String(), `"quantity":0`) || !strings.Contains(r.Body.String(), `"total_count":1`) {
		t.Fatalf("expected 200 for location_id=12, got %d %s", r.Code, r.Body.String())
	}
	if r := call(""); r.Code != 200 {
		t.Fatalf("expected 200 for default location_id, got %d", r.Code)
	}
}
