package marketpricing

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/team"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/marketpricing"
	"tabcommerce.io/platform/pgtest"
)

const locationsPath = "/api/v1/catalogs/retail/company-locations"

func TestCatalogCompanyLocationPermissions(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	team.NewHandler(nil).BeforeRegister(api)
	NewHandler(module.New(module.Deps{})).Register(api)
	for _, tc := range []struct {
		method      string
		permissions []string
	}{
		{"GET", []string{"markets.read"}},
		{"GET", []string{"customers.read"}},
		{"PUT", []string{"markets.read", "customers.read", "customers.write"}},
		{"PUT", []string{"markets.read", "customers.read", "markets.write"}},
		{"PUT", []string{"customers.read", "customers.write", "markets.write"}},
		{"PUT", []string{"markets.read", "customers.write", "markets.write"}},
	} {
		body := ""
		if tc.method == "PUT" {
			body = `{"expected_version":"v","changes":[{"id":"1","revision":"1","assigned":true}]}`
		}
		req := httptest.NewRequest(tc.method, locationsPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		access := accounts.Access{Role: "staff", StoreID: uuid.New(), UserID: uuid.New(), Permissions: tc.permissions}
		router.ServeHTTP(w, req.WithContext(identity.WithAccess(t.Context(), access)))
		if w.Code != 403 {
			t.Fatalf("%s %v got %d: %s", tc.method, tc.permissions, w.Code, w.Body)
		}
	}
}

func TestCatalogCompanyLocationInput(t *testing.T) {
	router := nativeDBRouter(nil)
	const change = `{"id":"1","revision":"1","assigned":true}`
	for _, bad := range []string{"?after=9999999999999999999", "?after=-3", "?q=%00"} {
		if w := do(router, uuid.New(), "GET", locationsPath+bad, ""); w.Code != 422 {
			t.Fatalf("query %s: %d %s", bad, w.Code, w.Body)
		}
	}
	for _, body := range []string{
		`{"expected_version":"v","changes":[]}`,
		`{"expected_version":"v","changes":[` + strings.Repeat(change+",", 200) + change + `]}`,
		`{"expected_version":"v","changes":[{"id":"1","revision":"1"}]}`,
		`{"expected_version":"v","changes":[{"id":"1","revision":"1","assigned":true},{"id":"1","revision":"1","assigned":false}]}`,
		`{"expected_version":"v","changes":[{"id":"9999999999999999999","revision":"1","assigned":true}]}`,
	} {
		if w := do(router, uuid.New(), "PUT", locationsPath, body); w.Code != 422 {
			t.Fatalf("%s got %d: %s", body, w.Code, w.Body)
		}
	}
	cat := `{"id":"retail","name":"Retail","currency":"USD","currency_decimals":2,"price_adjustment_percent":0,"selection":"all","product_ids":[],"market_ids":[],"company_location_count":1}`
	if w := do(router, uuid.New(), "PUT", "/api/v1/catalogs", `{"expected_version":"v","catalogs":[`+cat+`]}`); w.Code != 422 || !strings.Contains(w.Body.String(), "company_location_count") {
		t.Fatalf("count writable: %d: %s", w.Code, w.Body)
	}
	var data CatalogSettings
	if err := json.Unmarshal([]byte(`{"version":"v","catalogs":[`+cat+`]}`), &data); err != nil || len(data.Catalogs) != 1 || data.Catalogs[0].CompanyLocationCount == nil || *data.Catalogs[0].CompanyLocationCount != 1 {
		t.Fatal("count missing", err)
	}
}

func TestCatalogCompanyLocationAssignments(t *testing.T) {
	ctx := t.Context()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	owner := uuid.NewSHA1(store, []byte("owner"))
	if _, err := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,'catalog@example.test','Owner','x')`, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.store_settings(currency,price_decimals) VALUES('USD',2);
 INSERT INTO store_markets(markets,fx) VALUES('[`+usStored+`]','{}');
 INSERT INTO commerce.catalog_settings(version) VALUES(gen_random_uuid());
 SELECT commerce.replace_catalogs('[
   {"id":"retail","name":"Retail","currency":"USD","currency_decimals":2,"selection":"all"},
   {"id":"trade","name":"Trade","currency":"USD","currency_decimals":2,"selection":"all"},
   {"id":"euro","name":"Euro","currency":"EUR","currency_decimals":2,"selection":"all"}
 ]');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
 (1,NULL,'Northwind','{}'),
 (2,1,'West','{"catalog":"trade","terms":"net30","custom":{"amount":12345678901234567890}}'),
 (53,NULL,'Northwind East','{}'),
 (3,53,'East','{"catalog":"retail"}'),
 (4,1,'Center','{}');
 INSERT INTO commerce.company_records(id,parent_id,name) SELECT n,1,'Outlet '||n FROM generate_series(5,52) n;`); err != nil {
		t.Fatal(err)
	}
	router := nativeDBRouter(db)
	get := func(query string) CatalogCompanyLocations {
		t.Helper()
		w := do(router, store, "GET", locationsPath+query, "")
		var out struct{ Data CatalogCompanyLocations }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Data.Version == "" || out.Data.Nodes == nil {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
		return out.Data
	}
	page := get("?q=NORTHwind")
	if !page.HasMore || len(page.Nodes) != 50 || page.Nodes[49].ID != "51" || page.TotalAssigned != 1 || page.Nodes[0].CompanyID != "1" || page.Nodes[0].Company != "Northwind" || page.Nodes[1].CompanyID != "53" || !slices.Equal(page.Nodes[0].CatalogIDs, []string{"trade"}) || page.Nodes[2].CatalogIDs == nil {
		t.Fatalf("first page: %+v", page)
	}
	if tail := get("?after=51"); tail.HasMore || len(tail.Nodes) != 1 || tail.Nodes[0].ID != "52" || tail.TotalAssigned != 1 {
		t.Fatalf("last page: %+v", tail)
	}
	if empty := get("?q=wes&assigned_only=true"); len(empty.Nodes) != 0 || empty.TotalAssigned != 1 {
		t.Fatalf("filtered page: %+v", empty)
	}
	if w := do(router, store, "GET", "/api/v1/catalogs/gone/company-locations", ""); w.Code != 404 {
		t.Fatalf("missing catalog: %d %s", w.Code, w.Body)
	}
	put := func(catalog, version, changes string, want int) string {
		t.Helper()
		w := do(router, store, "PUT", "/api/v1/catalogs/"+catalog+"/company-locations", `{"expected_version":"`+version+`","changes":[`+changes+`]}`)
		if w.Code != want {
			t.Fatalf("write %s: %d want %d: %s", changes, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	const add = `{"id":"2","revision":"1","assigned":true}`
	const remove = `{"id":"3","revision":"1","assigned":false}`
	v := page.Version
	put("retail", "old", add, 409)
	put("retail", v, add+`,{"id":"3","revision":"2","assigned":false}`, 409)
	put("retail", v, add+`,{"id":"1","revision":"1","assigned":true}`, 409)
	put("euro", v, add, 422)
	if body := put("retail", v, remove+","+add, 200); !strings.Contains(body, `"updated":2`) {
		t.Fatal(body)
	}
	if body := put("retail", v, `{"id":"2","revision":"2","assigned":true}`, 200); !strings.Contains(body, `"updated":0`) {
		t.Fatal(body)
	}
	put("retail", v, add, 409)
	current := get("?assigned_only=true")
	if current.TotalAssigned != 1 || len(current.Nodes) != 1 || current.Nodes[0].ID != "2" || current.Nodes[0].Revision != "2" || !slices.Equal(current.Nodes[0].CatalogIDs, []string{"trade", "retail"}) {
		t.Fatalf("assigned: %+v", current)
	}
	var ok bool
	if err := db.QueryRow(ctx, `SELECT
 EXISTS(SELECT FROM commerce.company_records WHERE id=2 AND purchasing='{"catalog":"trade","catalog_ids":["trade","retail"],"terms":"net30","custom":{"amount":12345678901234567890}}'::jsonb) AND
 EXISTS(SELECT FROM commerce.company_records WHERE id=3 AND revision=2 AND purchasing='{"catalog":"","catalog_ids":[]}'::jsonb) AND
 EXISTS(SELECT FROM audit_events WHERE action='catalog_company_locations.update' AND outcome='succeeded' AND resource_id='retail')`).Scan(&ok); err != nil || !ok {
		t.Fatalf("assignment or audit missing: %v", err)
	}
	w := do(router, store, "GET", "/api/v1/catalogs", "")
	var settings struct{ Data CatalogSettings }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &settings) != nil || len(settings.Data.Catalogs) != 3 {
		t.Fatal(w.Body)
	}
	for _, c := range settings.Data.Catalogs {
		want := int64(1)
		if c.ID == "euro" {
			want = 0
		}
		if c.CompanyLocationCount == nil || *c.CompanyLocationCount != want {
			t.Fatalf("count for %s: %s", c.ID, w.Body)
		}
	}
	// The only remaining retail assignment is a secondary one. Its foreign
	// key must still stop replacement and roll back the catalog version.
	remaining := make([]CatalogInput, 0, 2)
	for _, catalog := range settings.Data.Catalogs {
		if catalog.ID != "retail" {
			remaining = append(remaining, catalog.CatalogInput)
		}
	}
	payload, err := json.Marshal(SaveCatalogsInput{ExpectedVersion: v, Catalogs: remaining})
	if err != nil {
		t.Fatal(err)
	}
	if res := do(router, store, "PUT", "/api/v1/catalogs", string(payload)); res.Code != 422 || !strings.Contains(res.Body.String(), "Reassign company locations") {
		t.Fatalf("removing assigned secondary catalog: %d %s", res.Code, res.Body)
	}
	req := httptest.NewRequest("GET", "/api/v1/catalogs", nil)
	staff := accounts.Access{StoreID: store, UserID: uuid.New(), Role: "staff", Permissions: []string{"markets.read"}}
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req.WithContext(identity.WithAccess(ctx, staff)))
	if w.Code != 200 || strings.Contains(w.Body.String(), "company_location_count") {
		t.Fatalf("market-only access: %d %s", w.Code, w.Body)
	}
	// Existing assignments must be removable even if the primary market
	// currency has since changed and the remaining catalog is incompatible.
	if _, err := db.Exec(ctx, `UPDATE store_markets SET markets=jsonb_set(markets,'{0,currency}','"EUR"')`); err != nil {
		t.Fatal(err)
	}
	put("trade", v, `{"id":"2","revision":"2","assigned":false}`, 200)
	if err := db.QueryRow(ctx, `SELECT revision=3 AND purchasing @> '{"catalog":"retail","catalog_ids":["retail"]}'::jsonb FROM commerce.company_records WHERE id=2`).Scan(&ok); err != nil || !ok {
		t.Fatalf("primary catalog not promoted: %v", err)
	}
}
