package woocompat_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	routes "tabcommerce.io/api/internal/http/routes/woocompat"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	woo "tabcommerce.io/api/internal/modules/woocompat"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

type fixture struct {
	db          *pgxpool.Pool
	handler     *routes.Handler
	key, secret string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := t.Context()
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	user := uuid.New()
	for _, sql := range []string{
		`INSERT INTO commerce.orders(id,order_state,currency,total_amount,updated_at) VALUES(710,'processing','EUR',10,'2026-01-03'),(711,'processing','EUR',10,'2026-01-02'),(712,'processing','EUR',10,'2026-01-01')`,
		`INSERT INTO commerce.order_lines(order_id,id,product_id,title,sku,quantity,virtual) VALUES(710,1,810,'Shirt','SKU',2,false)`,
		`INSERT INTO commerce.products(id,title,slug,status,product_kind,sku,manage_stock,regular_price) VALUES(810,'Shirt','shirt','active','simple','SKU',true,5),(811,'Tee','tee','active','variable','TEE',false,8)`,
		`INSERT INTO commerce.product_variants(id,product_id,status,regular_price) VALUES(812,811,'publish',8)`,
		`INSERT INTO commerce.stock_owners(owner_id) VALUES(810)`,
		`INSERT INTO commerce.stock_locations(location_id,rank,active,fulfills_online) VALUES(0,0,true,false)`,
		`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(810,0,4)`,
	} {
		if _, e := db.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,'erp@example.test','Owner','test')`, user); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user); e != nil {
		t.Fatal(e)
	}
	tokens := integrations.New(integrations.Deps{DB: db})
	c, e := tokens.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: "ERP", Scopes: []string{"orders.read", "orders.write", "shipments.write", "products.read", "products.write", "inventory.write"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	log := audit.New(audit.Deps{DB: db, Logger: slog.Default()})
	s := &woo.Service{Orders: orders.New(orders.Deps{DB: db, Audit: log}), Products: products.New(products.Deps{DB: db, Audit: log})}
	k, secret := c.WooPair()
	return &fixture{db, routes.New("admin.test", tokens, s), k, secret}
}
func (f *fixture) call(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://admin.test"+routes.Prefix+path, strings.NewReader(body))
	r.SetBasicAuth(f.key, f.secret)
	if method != "GET" {
		r.Header.Set("Idempotency-Key", "fixture-"+path)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}
func TestResponsesMatchRecordedWooShapes(t *testing.T) {
	f := setup(t)
	raw, e := os.ReadFile("testdata/erp.json")
	if e != nil {
		t.Fatal(e)
	}
	var calls []struct {
		Method, Path, Body string
		Status             int
		Fields             []string
		List               bool
	}
	if e = json.Unmarshal(raw, &calls); e != nil {
		t.Fatal(e)
	}
	for _, c := range calls {
		w := f.call(c.Method, c.Path, c.Body)
		if w.Code != c.Status {
			t.Fatalf("%s %s: %d %s", c.Method, c.Path, w.Code, w.Body.String())
		}
		var object map[string]any
		if c.List {
			var rows []map[string]any
			if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) == 0 {
				t.Fatal(c.Path, w.Body.String())
			}
			object = rows[0]
		} else if e := json.Unmarshal(w.Body.Bytes(), &object); e != nil {
			t.Fatal(e)
		}
		for _, k := range c.Fields {
			if _, ok := object[k]; !ok {
				t.Errorf("%s missing %s", c.Path, k)
			}
		}
	}
}
