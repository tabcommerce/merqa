package inventoryops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/inventoryops"
	"tabcommerce.io/platform/pgtest"
)

func TestInventoryOperationsRoutes(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)

	key := uuid.NewString()
	var audited []string
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var item int64
	if err := db.QueryRow(t.Context(), `INSERT INTO commerce.products(title,slug,status,product_kind,sku,manage_stock) VALUES('Tee','tee','active','simple','TEE',true) RETURNING id`).Scan(&item); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO commerce.stock_locations(location_id,rank,active,pickup_enabled) VALUES(0,0,true,false)`)
	exec(`INSERT INTO commerce.stock_locations(location_id,rank,country_code,pickup_enabled) VALUES(3,1,'US',true)`)
	exec(`INSERT INTO commerce.stock_owners(owner_id) VALUES($1)`, item)
	exec(`INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,0,9), ($1,3,2)`, item)
	svc := module.New(module.Deps{DB: db, Record: func(_ context.Context, _ audit.Actor, write audit.Write, err error) {
		raw, _ := json.Marshal(write)
		audited = append(audited, string(raw))
	}})
	router := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	peerDB := pgtest.IsolatedPool(t)
	peerID := pgtest.Store(t, peerDB)
	peer := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: peerDB})).Register(humachi.New(peer, huma.DefaultConfig("test", "1")))
	call := func(method, path, body string, tenant uuid.UUID, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/inventory-operations/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if tenant != uuid.Nil {
			r = r.WithContext(identity.WithStore(r.Context(), uuid.New(), tenant))
		}
		w := httptest.NewRecorder()
		target := router
		if tenant == peerID {
			target = peer
		}
		target.ServeHTTP(w, r)
		if w.Code != want || want == 200 && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	path := fmt.Sprintf("stock.count/%d/requests/%s", item, key)
	call("POST", path+"/apply", "{}", uuid.Nil, 401)
	call("POST", "locations/rank", `{"ids":[3],"expected_version":"old"}`, uuid.Nil, 401)
	for _, body := range []string{`{"ids":[],"expected_version":"v"}`, `{"ids":[3,3],"expected_version":"v"}`, `{"ids":[0],"expected_version":"v"}`, `{"ids":[3]}`} {
		call("POST", "locations/rank", body, store, 422)
	}
	// A store needs no connection: one without locations has an empty list.
	if empty := call("GET", "locations", "", peerID, 200); !strings.Contains(empty, `"items":[]`) {
		t.Fatal(empty)
	}
	locs := call("GET", "locations", "", store, 200)
	for _, part := range []string{`"id":3`, `"country_code":"US"`, `"pickup_enabled":true`, `"rank":1`, `"read_only":false`} {
		if !strings.Contains(locs, part) {
			t.Fatal(locs)
		}
	}
	if strings.Contains(locs, `"markets"`) || strings.Contains(locs, `"id":0`) {
		t.Fatal(locs)
	}
	call("POST", "location.save/3/requests/"+key+"/apply", `{"expected_version":"v","address":"private"}`, store, 404)
	call("POST", "locations/rank", `{"ids":[3],"expected_version":"valid"}`, store, 409)
	call("POST", "unknown/17/requests/"+key+"/apply", "{}", store, 404)
	call("GET", "stock/999999999", "", store, 404)
	call("GET", "requests/"+key, "", store, 404)
	raw := call("GET", fmt.Sprintf("stock/%d", item), "", store, 200)
	var stock struct{ Data module.Stock }
	if err := json.Unmarshal([]byte(raw), &stock); err != nil || stock.Data.Name != "Tee" || stock.Data.SKU != "TEE" || stock.Data.Quantity != 11 || stock.Data.ReadOnly || len(stock.Data.Balances) != 2 || stock.Data.Balances[0].Quantity != 9 || stock.Data.Balances[1].LocationID != 3 {
		t.Fatal(raw, err)
	}
	if s := call("POST", path+"/prepare", "", store, 200); !strings.Contains(s, `"state":"prepared"`) {
		t.Fatal(s)
	}
	body := fmt.Sprintf(`{"expected_version":%q,"location_id":3,"quantity":9,"reason":"Private supplier text"}`, stock.Data.Version)
	// Prevent inventory updates (Settings) refuses the write; nothing changes.
	exec(`INSERT INTO commerce.store_settings(inventory_locked) VALUES(true)`)
	if s := call("POST", path+"/apply", body, store, 409); !strings.Contains(s, "inventory_conflict") {
		t.Fatal(s)
	}
	exec(`UPDATE commerce.store_settings SET inventory_locked=false WHERE true`)
	call("POST", path+"/apply", strings.Replace(body, stock.Data.Version, "stale", 1), store, 409)
	for i := 0; i < 2; i++ {
		if s := call("POST", path+"/apply", body, store, 200); !strings.Contains(s, `"state":"applied"`) {
			t.Fatal(s)
		}
	}
	if s := call("POST", path+"/apply", strings.Replace(body, `"quantity":9`, `"quantity":8`, 1), store, 409); !strings.Contains(s, "edit_conflict") {
		t.Fatal(s)
	}
	if s := call("GET", "requests/"+key, "", store, 200); !strings.Contains(s, `"state":"applied"`) || !strings.Contains(s, `"action":"stock.count"`) {
		t.Fatal(s)
	}
	var named, commands int
	if err := db.QueryRow(t.Context(), `SELECT (SELECT quantity FROM commerce.stock_balances WHERE owner_id=$1 AND location_id=3),
		(SELECT count(*) FROM commerce.stock_commands WHERE true)`, item).Scan(&named, &commands); err != nil || named != 9 || commands != 1 {
		t.Fatal("count repeated or lost", named, commands, err)
	}
	move := fmt.Sprintf("stock.allocate/%d/requests/%s", item, uuid.NewString())
	call("POST", move+"/prepare", "", store, 200)
	raw = call("GET", fmt.Sprintf("stock/%d", item), "", store, 200)
	if err := json.Unmarshal([]byte(raw), &stock); err != nil || stock.Data.Quantity != 18 {
		t.Fatal(raw, err)
	}
	if s := call("POST", move+"/apply", fmt.Sprintf(`{"expected_version":%q,"location_id":3,"quantity":10,"direction":"assign"}`, stock.Data.Version), store, 409); !strings.Contains(s, "inventory_conflict") {
		t.Fatal(s)
	}
	if s := call("POST", move+"/apply", fmt.Sprintf(`{"expected_version":%q,"location_id":3,"quantity":4,"direction":"unassign"}`, stock.Data.Version), store, 200); !strings.Contains(s, `"state":"applied"`) {
		t.Fatal(s)
	}
	raw = call("GET", fmt.Sprintf("stock/%d", item), "", store, 200)
	if err := json.Unmarshal([]byte(raw), &stock); err != nil || stock.Data.Quantity != 18 || stock.Data.Balances[0].Quantity != 13 || stock.Data.Balances[1].Quantity != 5 || len(stock.Data.Movements) != 3 || stock.Data.Movements[0].Kind != "allocation" {
		t.Fatal(raw, err)
	}
	create := "document.create/0/requests/" + uuid.NewString()
	call("POST", create+"/prepare", "", store, 200)
	purchase := fmt.Sprintf(`{"kind":"purchase","destination_id":3,"supplier":"Private supplier","lines":[{"product_id":%d,"quantity":4}]}`, item)
	var receipt struct{ Data module.Receipt }
	raw = call("POST", create+"/apply", purchase, store, 200)
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil || receipt.Data.ResourceID == 0 {
		t.Fatal(raw, err)
	}
	docPath := fmt.Sprintf("documents/%d", receipt.Data.ResourceID)
	call("GET", docPath, "", peerID, 404)
	var doc struct{ Data module.StockDocument }
	raw = call("GET", docPath, "", store, 200)
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.Data.Kind != "purchase" || doc.Data.State != "draft" {
		t.Fatal(raw, err)
	}
	order := fmt.Sprintf("document.transition/%d/requests/%s", doc.Data.ID, uuid.NewString())
	call("POST", order+"/prepare", "", store, 200)
	call("POST", order+"/apply", fmt.Sprintf(`{"transition":"order","expected_version":%q}`, doc.Data.Version), store, 200)
	if raw = call("GET", "documents?kind=purchase", "", store, 200); !strings.Contains(raw, `"state":"ordered"`) {
		t.Fatal(raw)
	}
	if len(audited) < 5 || strings.Contains(strings.Join(audited, " "), "Private supplier") {
		t.Fatal("unsafe or missing audit", audited)
	}
}
