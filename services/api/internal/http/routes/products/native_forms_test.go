package products

import (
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
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/platform/pgtest"
)

func TestNativeProductFormsAndVariableInventory(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db, Audit: discoveryAudit{}})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	ctx := identity.WithAccess(t.Context(), accounts.Access{StoreID: store, UserID: uuid.New(), Role: "staff", Permissions: []string{"products.write", "products.delete"}})
	send := func(method, path, body string, status int, contains string) json.RawMessage {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if status == 422 && contains == "body.options" && (!strings.Contains(rec.Body.String(), "Size") || !strings.Contains(rec.Body.String(), "Small")) {
			t.Fatal(rec.Body.String())
		}
		if rec.Code != status || !strings.Contains(rec.Body.String(), contains) {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		var result struct{ Data json.RawMessage }
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	base := "/api/v1/products"
	send("POST", base, `{"name":"Shirt","type":"variable","options":[{"name":"Color","values":[{"name":"Navy","metaobject_id":"123"}]}]}`, 403, "permission_required")
	ctx = identity.WithAccess(t.Context(), accounts.Access{StoreID: store, UserID: uuid.New(), Role: "staff", Permissions: []string{"products.write", "products.delete", "content.read"}})
	linked := send("POST", base, `{"name":"Hat","type":"variable","category":"accessories","options":[{"name":"Color","values":[{"name":"Navy","standard_color":"navy"}]}]}`, 201, `"metaobject_id":"`)
	var hat module.Product
	if err := json.Unmarshal(linked, &hat); err != nil || hat.Category != "accessories" {
		t.Fatal(hat, err)
	}
	send("PATCH", fmt.Sprintf("%s/%d", base, hat.ID), fmt.Sprintf(`{"product":{"options":[{"id":%d,"name":"Color","values":[{"id":%d,"name":"Navy","metaobject_id":""}]}]}}`, hat.Options[0].ID, hat.Options[0].Values[0].ID), 200, `"name":"Navy"`)
	send("POST", base, `{"name":"Mug","type":"simple","description":"Linen","sku":"LIN","regular_price":"20","sale_price":"","status":"draft","options":[],"idempotency_key":"product-01234567890"}`, 201, `"regular_price":"20"`)
	raw := send("POST", base, `{"name":"Shirt","type":"variable","description":"Linen","sku":"SHIRT","status":"draft","stock_quantity":9,"options":[{"name":"Size","values":[{"name":"Small"}]}],"idempotency_key":"product-11234567890"}`, 201, `"type":"variable"`)
	var parent module.Product
	if err := json.Unmarshal(raw, &parent); err != nil || parent.ID == 0 {
		t.Fatal(parent, err)
	}
	path := fmt.Sprintf("%s/%d", base, parent.ID)
	raw = send("PATCH", path+"/variations", `{"create":{"selected_options":[{"name":"Size","value":"Small"}],"sku":"LIN-S","regular_price":"20","sale_price":""}}`, 200, `"sku":"LIN-S"`)
	var changes module.VariationsResult
	if err := json.Unmarshal(raw, &changes); err != nil || len(changes.Saved) != 1 || !changes.Saved[0].StockManagedByParent {
		t.Fatal(changes, err)
	}
	id := changes.Saved[0].ID
	send("PATCH", path, `{"product":{"options":[]}}`, 422, "body.options")
	send("PATCH", path, fmt.Sprintf(`{"product":{"options":[{"id":%d,"name":"Size","values":[{"name":"Other"}]}]}}`, parent.Options[0].ID), 422, "body.options[0]")
	send("PATCH", path+"/variations", fmt.Sprintf(`{"variations":[{"id":%d,"selected_options":[{"value_id":999999}]}]}`, id), 422, "")
	send("PATCH", path+"/variations", fmt.Sprintf(`{"variations":[{"id":%d,"sku":"LIN-2"}]}`, id), 200, `"sku":"LIN-2"`)
	send("POST", path+"/inventory/state", `{"expected_state":{"quantity":9,"manage_stock":true,"stock_status":"instock"},"state":{"quantity":null,"manage_stock":false,"stock_status":"onbackorder"}}`, 200, `"stock_status":"instock"`)
	send("GET", path, "", 200, `"manage_stock":false`)
	stockChange := `{"variation_id":%d,"expected_state":{"manage_stock":false,"stock_status":"instock","quantity":null},"state":{"manage_stock":true,"stock_status":"instock","quantity":5}}`
	send("POST", path+"/inventory/state", fmt.Sprintf(stockChange, parent.ID), 404, "product_not_found")
	if _, err := db.Exec(ctx, `INSERT INTO commerce.store_settings(inventory_locked) VALUES(true) ON CONFLICT(singleton) DO UPDATE SET inventory_locked=true`); err != nil {
		t.Fatal(err)
	}
	send("POST", path+"/inventory/state", fmt.Sprintf(stockChange, id), 409, "inventory_locked")
	send("PATCH", path, `{"product":{"regular_price":"25","manage_stock":true}}`, 409, "inventory_locked")
	send("PATCH", path+"/variations", fmt.Sprintf(`{"variations":[{"id":%d,"manage_stock":true}]}`, id), 409, "inventory_locked")
	send("PATCH", path, `{"product":{"seo_title":"Search title","seo_description":"Search snippet"}}`, 200, `"seo_description":"Search snippet"`)
	send("PATCH", path+"/variations", fmt.Sprintf(`{"delete":[%d]}`, id), 200, fmt.Sprintf(`"deleted":[%d]`, id))
}
