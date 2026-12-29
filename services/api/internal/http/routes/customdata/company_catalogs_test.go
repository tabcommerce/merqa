package customdata

import (
	"encoding/json"
	"fmt"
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
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/platform/pgtest"
)

func TestCompanyCatalogAssignments(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES ('[{"id":"us","primary":true,"currency":"USD","currency_decimals":2}]');
	 INSERT INTO commerce.catalog_settings DEFAULT VALUES;
	 SELECT commerce.replace_catalogs('[
	  {"id":"first","currency":"USD","currency_decimals":2,"selection":"all"},
	  {"id":"second","currency":"USD","currency_decimals":2,"selection":"all"},
	  {"id":"foreign","currency":"CAD","currency_decimals":2,"selection":"all"}]');
	 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
	  (1,NULL,'Books','{}'), (2,1,'West','{"catalog":"first","buyers":{},"address":{},"flexible":true}')`); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	team.NewHandler(nil).BeforeRegister(api)
	NewHandler(customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db}})).Register(api)

	save := func(revision int, markets bool, catalogs string, status int, want ...string) {
		t.Helper()
		access := accounts.Access{UserID: uuid.New(), StoreID: store, Role: "staff", Permissions: []string{"customers.read", "customers.write"}}
		if markets {
			access.Permissions = append(access.Permissions, "markets.read")
		}
		body := fmt.Sprintf(`{"id":"2","parent":"1","name":"West","expected_revision":"%d","expected_schema_revision":"0","idempotency_key":"%s",
		 "purchasing":{"buyers":{},"terms":30,"address":{},"review":true,"flexible":true,%s}}`, revision, uuid.New(), catalogs)
		req := httptest.NewRequest("POST", "/api/v1/custom-data/companies", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(identity.WithAccess(ctx, access)))
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", catalogs, w.Code, status, w.Body)
		}
		if status == 200 {
			var out struct{ Data customdata.CompanyRecord }
			first := ""
			if len(want) != 0 {
				first = want[0]
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Data.Purchasing == nil ||
				out.Data.Purchasing.Catalog != first || !slices.Equal(out.Data.Purchasing.CatalogIDs, want) {
				t.Fatalf("%s: expected %v, got %s (%v)", catalogs, want, w.Body, err)
			}
		}
	}
	const both = `"catalog":"first","catalog_ids":["first","second"]`
	save(1, false, both, 403)
	save(1, true, `"catalog":"first","catalog_ids":["first","missing"]`, 422)
	save(1, true, `"catalog":"first","catalog_ids":["first","foreign"]`, 422)
	save(1, true, `"catalog":"first","catalog_ids":["first","first"]`, 422)
	save(1, true, both, 200, "first", "second")
	save(2, false, `"catalog":"first"`, 200, "first", "second")
	save(3, false, `"catalog":""`, 403)
	save(3, false, `"catalog":"first","catalog_ids":[]`, 403)
	save(3, true, `"catalog":"first","catalog_ids":[]`, 200)
	save(4, true, `"catalog":"second"`, 200, "second")
	save(5, true, `"catalog":""`, 200)
	save(6, true, both, 200, "first", "second")
	// A market change can strand more than one old assignment. Let the
	// merchant remove them individually, without allowing new mismatches.
	if _, err := db.Exec(ctx, `UPDATE store_markets SET markets=jsonb_set(markets,'{0,currency}','"CAD"')`); err != nil {
		t.Fatal(err)
	}
	save(7, true, `"catalog":"first","catalog_ids":["first"]`, 200, "first")
	save(8, true, both, 422)
	save(8, true, `"catalog":""`, 200)
}
