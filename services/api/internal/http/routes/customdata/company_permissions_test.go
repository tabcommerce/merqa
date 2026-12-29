package customdata

import (
	"encoding/json"
	"net/http/httptest"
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

func TestCompanyOrderSummaryPermissions(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.store_settings(currency,price_decimals) VALUES('USD',2);
	 INSERT INTO commerce.company_records(id,parent_id,name) VALUES(1,NULL,'North'),(2,1,'West');
	 INSERT INTO commerce.orders(id,order_state,currency,total_amount,business_purchase)
	 VALUES(20,'checkout-draft','USD',20,'{"location_id":"2"}')`); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	team.NewHandler(nil).BeforeRegister(api)
	NewHandler(customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db}})).Register(api)

	for _, tc := range []struct {
		name        string
		role        string
		permissions []string
		status      int
		orders      bool
	}{
		{"orders only", "staff", []string{"orders.read"}, 403, false},
		{"customers only", "staff", []string{"customers.read"}, 200, false},
		{"customer editor", "staff", []string{"customers.read", "customers.write"}, 200, false},
		{"both", "staff", []string{"customers.read", "orders.read"}, 200, true},
		{"owner", "owner", nil, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			access := accounts.Access{UserID: uuid.New(), StoreID: store, Role: tc.role, Permissions: tc.permissions}
			for _, query := range []string{"", "?id=1&include_orders=true&IncludeOrders=true"} {
				req := httptest.NewRequest("GET", "/api/v1/custom-data/companies"+query, nil)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req.WithContext(identity.WithAccess(ctx, access)))
				if w.Code != tc.status {
					t.Fatalf("%s: got %d, want %d: %s", query, w.Code, tc.status, w.Body)
				}
				if w.Code != 200 {
					continue
				}
				var out struct {
					Data struct{ Nodes []map[string]json.RawMessage }
				}
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Data.Nodes) != 1 {
					t.Fatalf("expected one company: %s (%v)", w.Body, err)
				}
				raw, present := out.Data.Nodes[0]["order_summary"]
				if present != tc.orders {
					t.Fatalf("%s: order_summary present=%t, want %t", query, present, tc.orders)
				}
				if present {
					var summary struct {
						DraftOrders int `json:"draft_orders"`
					}
					if err := json.Unmarshal(raw, &summary); err != nil || summary.DraftOrders != 1 {
						t.Fatalf("expected the company's draft order: %s (%v)", raw, err)
					}
				}
			}
		})
	}
}
