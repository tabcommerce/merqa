package bootstrap

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Synthetic, loopback-only UI fixture. Real Woo listing/CAS behavior belongs to test-inventory-list.php and test-inventory.php.
func TestInventoryPageBrowserFixture(t *testing.T) {
	if os.Getenv("PW_INVENTORY_PAGE_BROWSER_TEST") != "1" {
		t.Skip("manual inventory UI fixture")
	}
	const store = "42eb8a2b-223c-4afd-811b-bec72dbb667a"
	var mu sync.Mutex
	state := "editable"
	readOnly := false
	quantities := map[int]int{7: 12, 8: 7, 82: 2}
	rows := []map[string]any{}
	for i := 0; i < 30; i++ {
		id, name, kind, parent, variant, sku, tracked := 100+i, "Canvas tote "+strconv.Itoa(i+1), "simple", 100+i, 0, "TOTE-"+strconv.Itoa(i+1), true
		switch i {
		case 0:
			id, name, parent, sku = 7, "Linen Shirt", 7, "LS-1"
		case 1:
			id, name, kind, parent, sku = 8, "Linen Shirt shared", "shared", 8, "LS-SHARED"
		case 2:
			id, name, kind, parent, variant, sku = 82, "Linen Shirt own", "variation", 8, 82, "LS-Large"
		case 3:
			name, tracked = "Gift wrapping", false
		}
		if _, ok := quantities[id]; !ok {
			quantities[id] = i
		}
		row := map[string]any{"id": id, "product_id": parent, "variation_id": variant, "name": name, "variant": "", "sku": sku, "image_url": "", "kind": kind, "manage_stock": tracked, "quantity": quantities[id], "stock_status": "instock", "low_stock_threshold": 3}
		if variant > 0 {
			row["variant"] = "Large"
		}
		if !tracked {
			row["quantity"] = nil
		}
		rows = append(rows, row)
	}
	stop := make(chan struct{}, 1)
	product := func(id int) map[string]any {
		kind := "simple"
		attrs := []any{}
		ids := []int{}
		if id == 8 {
			kind = "variable"
			attrs = []any{map[string]any{"id": 0, "name": "Size", "options": []string{"Small", "Large"}, "visible": true, "variation": true}}
			ids = []int{81, 82}
		}
		return map[string]any{"id": id, "name": "Linen Shirt", "slug": "linen-shirt", "type": kind, "status": "publish", "editable": true, "featured": false, "catalog_visibility": "visible", "description": "<p>Soft everyday linen.</p>", "short_description": "", "seo_title": "", "seo_description": "", "sku": "LS-1", "price": "60", "regular_price": "60", "sale_price": "", "tax_status": "taxable", "manage_stock": true, "stock_quantity": 12, "stock_status": "instock", "backorders": "no", "virtual": false, "weight": "0.3", "dimensions": map[string]string{"length": "", "width": "", "height": ""}, "categories": []any{}, "brands": []any{}, "tags": []any{}, "images": []any{}, "attributes": attrs, "variation_ids": ids, "total_sales": 0, "date_created": "", "date_modified": "2026-10-22T00:00:00"}
	}
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		reply := func(data any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": data}) }
		path := r.URL.Path
		switch {
		case path == "/api/v1/demo/state":
			if r.Method != "POST" {
				w.WriteHeader(405)
				return
			}
			state = r.URL.Query().Get("value")
			if state == "locked" {
				readOnly = true
			}
			if state == "editable" || state == "stale" {
				readOnly = false
			}
			w.WriteHeader(204)
		case path == "/api/v1/demo/stop":
			select {
			case stop <- struct{}{}:
			default:
			}
			w.WriteHeader(204)
		case path == "/api/v1/inventory":
			if state == "list-error" {
				w.WriteHeader(504)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "woo_unreachable", "message": "Could not load Woo inventory"}})
				return
			}
			filtered := []map[string]any{}
			q, view := strings.ToLower(r.URL.Query().Get("q")), r.URL.Query().Get("view")
			for _, source := range rows {
				row := map[string]any{}
				for k, v := range source {
					row[k] = v
				}
				id, tracked := row["id"].(int), row["manage_stock"].(bool)
				quantity := quantities[id]
				if tracked {
					row["quantity"] = quantity
					if quantity <= 0 {
						row["stock_status"] = "outofstock"
					}
				}
				if !strings.Contains(strings.ToLower(row["name"].(string)+" "+row["sku"].(string)), q) {
					continue
				}
				if view == "tracked" && !tracked || view == "untracked" && tracked || view == "low" && (!tracked || quantity > 3) || view == "outofstock" && row["stock_status"] != "outofstock" {
					continue
				}
				filtered = append(filtered, row)
			}
			sort.SliceStable(filtered, func(i, j int) bool {
				a, b := filtered[i], filtered[j]
				switch r.URL.Query().Get("sort") {
				case "title_desc":
					return a["name"].(string) > b["name"].(string)
				case "sku_asc":
					return a["sku"].(string) < b["sku"].(string)
				case "quantity_asc", "quantity_desc":
					if a["quantity"] == nil {
						return false
					}
					if b["quantity"] == nil {
						return true
					}
					if r.URL.Query().Get("sort") == "quantity_asc" {
						return a["quantity"].(int) < b["quantity"].(int)
					}
					return a["quantity"].(int) > b["quantity"].(int)
				default:
					return a["name"].(string) < b["name"].(string)
				}
			})
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page < 1 {
				page = 1
			}
			total := len(filtered)
			start := (page - 1) * 25
			if start > total {
				start = total
			}
			end := start + 25
			if end > total {
				end = total
			}
			reply(map[string]any{"nodes": filtered[start:end], "page_info": map[string]any{"total_count": total, "has_previous_page": page > 1, "has_next_page": end < total}})
		case path == "/api/v1/account":
			reply(map[string]any{"id": store, "name": "Test merchant", "email": "test@example.test"})
		case path == "/api/v1/instance":
			reply(map[string]any{"registration": "open", "multi_store": true})
		case path == "/api/v1/stores":
			reply([]any{map[string]any{"id": store, "name": "Inventory acceptance", "handle": "inventory", "role": "owner", "storefront_url": "https://example.test"}})
		case path == "/api/v1/store":
			reply(map[string]any{"id": store, "name": "Inventory acceptance", "created_at": "2026-10-22T00:00:00Z", "domains": []any{}, "connection": map[string]any{"site_url": "https://example.test", "verified_at": "2026-10-22T00:00:00Z", "updated_at": "2026-10-22T00:00:00Z"}})
		case path == "/api/v1/store/inventory":
			var in struct {
				ReadOnly bool `json:"read_only"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if state != "save-error" {
				readOnly = in.ReadOnly
			}
			if state == "save-error" || state == "lost-response" {
				w.WriteHeader(502)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "woo_rejected", "message": "Could not confirm save. Reload the setting."}})
				return
			}
			reply(map[string]any{"read_only": readOnly})
		case path == "/api/v1/store/shop":
			if state == "error" {
				w.WriteHeader(504)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "woo_unreachable", "message": "Test outage"}})
				return
			}
			p := map[string]any{"name": "Inventory acceptance", "currency": "USD", "currency_symbol": "$", "price_decimals": 2, "weight_unit": "kg", "dimension_unit": "cm", "admin_url": "https://woo.tabb2b.com/wp-admin/"}
			if state != "unknown" {
				p["inventory"] = map[string]any{"read_only": readOnly}
			}
			reply(p)
		case path == "/api/v1/product-categories" || path == "/api/v1/product-tags" || path == "/api/v1/themes":
			reply([]any{})
		case path == "/api/v1/custom-data/types":
			reply(map[string]any{"types": []any{}})
		case path == "/api/v1/metafield-definitions":
			reply(map[string]any{"nodes": []any{}, "page_info": map[string]any{"has_next_page": false}, "schema_revision": "1"})
		case strings.HasPrefix(path, "/api/v1/metafields/"):
			reply(map[string]any{"owner_type": "product", "owner_id": "7", "version": "1", "schema_revision": "1", "values": map[string]any{}})
		case strings.HasPrefix(path, "/api/v1/content/"):
			reply(map[string]any{"nodes": []any{}, "page_info": map[string]any{"has_next_page": false}})
		case strings.HasSuffix(path, "/inventory"):
			if state == "stale" || readOnly {
				state = "locked"
				readOnly = true
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "inventory_locked", "message": "Inventory updates are disabled in Settings. Turn off Prevent inventory updates to edit stock."}})
				return
			}
			var in struct {
				Quantity  int `json:"quantity"`
				Expected  int `json:"expected_quantity"`
				Variation int `json:"variation_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			id, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/products/"), "/inventory"))
			if in.Variation > 0 {
				id = in.Variation
			}
			if state == "conflict" {
				quantities[id]--
				state = "editable"
			}
			if quantities[id] != in.Expected {
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "inventory_changed", "message": "Stock changed", "details": []any{map[string]any{"details": map[string]any{"current_quantity": quantities[id]}}}}})
				return
			}
			quantities[id] = in.Quantity
			if state == "lost-response" {
				w.WriteHeader(504)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "woo_unreachable", "message": "Could not confirm adjustment"}})
				return
			}
			reply(map[string]any{"product_id": id, "quantity": in.Quantity, "stock_status": "instock"})
		case strings.HasSuffix(path, "/variations"):
			list := []any{}
			for i, name := range []string{"Small", "Large"} {
				list = append(list, map[string]any{"id": 81 + i, "status": "publish", "sku": "LS-" + name, "regular_price": "60", "sale_price": "", "manage_stock": i == 1, "stock_managed_by_parent": i == 0, "stock_quantity": 5, "stock_status": "instock", "virtual": false, "backorders": "no", "weight": "", "dimensions": map[string]string{"length": "", "width": "", "height": ""}, "attributes": []any{map[string]any{"id": 0, "name": "Size", "option": name}}, "image": nil})
			}
			reply(list)
		case strings.HasPrefix(path, "/api/v1/products/") || path == "/api/v1/products":
			id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v1/products/"))
			if id == 0 {
				id = 7
			}
			p := product(id)
			if r.Method == "PATCH" {
				var in struct {
					Product map[string]any `json:"product"`
				}
				_ = json.NewDecoder(r.Body).Decode(&in)
				for key, value := range in.Product {
					p[key] = value
				}
			}
			reply(p)
		default:
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "not_found", "message": "Fixture route unavailable"}})
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:8089")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	t.Log("Inventory page UI fixture :8089; state locked|editable|stale|unknown|error|list-error|conflict|lost-response")
	select {
	case <-stop:
	case <-time.After(55 * time.Minute):
	}
}
