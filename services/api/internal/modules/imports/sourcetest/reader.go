// Package sourcetest serves native WooCommerce and public WordPress fixtures.
package sourcetest

import (
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

//go:embed sample/*.json
var sample embed.FS
var Totals = map[string]int64{"terms": 9, "products": 4, "variations": 2, "media": 3, "customers": 2, "orders": 3, "reviews": 2, "content": 2}

type Reader struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
	refuse   http.HandlerFunc
	items    map[string][]json.RawMessage
}

func New(t testing.TB, extraCustomers int) *Reader {
	t.Helper()
	r := &Reader{items: map[string][]json.RawMessage{}}
	r.Server = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.Close)
	for resource := range Totals {
		raw, err := sample.ReadFile("sample/" + resource + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var items []json.RawMessage
		if err = json.Unmarshal(raw, &items); err != nil {
			t.Fatal(err)
		}
		r.items[resource] = items
	}
	for i := range extraCustomers {
		r.items["customers"] = append(r.items["customers"], json.RawMessage(fmt.Sprintf(`{"id":%d,"email":"buyer%d@example.test","date_created_gmt":"2025-04-01T00:00:00"}`, 1000+i, i)))
	}
	return r
}
func (r *Reader) Refuse(h http.HandlerFunc) { r.mu.Lock(); defer r.mu.Unlock(); r.refuse = h }
func (r *Reader) Requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.requests...)
}
func (r *Reader) SetOrders(rows []json.RawMessage) { r.items["orders"] = rows }
func (r *Reader) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.requests = append(r.requests, req.Method+" "+req.URL.Path)
	override := r.refuse
	r.mu.Unlock()
	if override != nil {
		override(w, req)
		return
	}
	route := strings.TrimPrefix(req.URL.Path, "/wp-json/")
	user, pass, ok := req.BasicAuth()
	if req.Method != "GET" || strings.HasPrefix(route, "wc/v3/") && (!ok || user != "ck_test" || pass != "cs_test") || !strings.HasPrefix(route, "wc/v3/") && ok {
		w.WriteHeader(401)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if route == "wc/v3/settings/general/woocommerce_currency" {
		fmt.Fprint(w, `{"id":"woocommerce_currency","value":"USD"}`)
		return
	}
	if strings.HasPrefix(route, "wc/v3/settings/") {
		fmt.Fprint(w, "[]")
		return
	}
	if route == "wc/v3/orders/505/refunds/506" {
		fmt.Fprint(w, `{"id":506,"amount":"10.00","date_created_gmt":"2026-02-12T00:00:00"}`)
		return
	}
	if !strings.HasPrefix(req.URL.Path, "/wp-json/") {
		if strings.HasSuffix(route, ".xml") {
			w.WriteHeader(404)
			return
		}
		fmt.Fprint(w, "<html><head><title>Oxford shirt | Shop</title></head></html>")
		return
	}
	resource := map[string]string{"wc/v3/products/categories": "terms", "wc/v3/products/tags": "terms", "wc/v3/products/brands": "terms", "wc/v3/products": "products", "wc/v3/products/202/variations": "variations", "wc/v3/customers": "customers", "wc/v3/orders": "orders", "wc/v3/products/reviews": "reviews", "wp/v2/pages": "content", "wp/v2/posts": "content", "wp/v2/media": "media"}[route]
	if resource == "" {
		w.WriteHeader(404)
		return
	}
	q := req.URL.Query()
	filterType := q.Get("type")
	rows := []map[string]any{}
	for _, raw := range r.items[resource] {
		var v map[string]any
		if json.Unmarshal(raw, &v) != nil {
			w.WriteHeader(500)
			return
		}
		if resource == "terms" && map[string]string{"product_cat": "wc/v3/products/categories", "product_tag": "wc/v3/products/tags", "product_brand": "wc/v3/products/brands"}[v["kind"].(string)] != route {
			continue
		}
		if resource == "content" && route != "wp/v2/"+v["type"].(string)+"s" || filterType != "" && filterType != v["type"] {
			continue
		}
		for _, k := range []string{"link", "permalink"} {
			if p, ok := v[k].(string); ok {
				v[k] = r.URL + p
			}
		}
		rows = append(rows, v)
	}
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("per_page"))
	if page < 1 || size < 1 {
		w.WriteHeader(400)
		return
	}
	w.Header().Set("X-WP-TotalPages", strconv.Itoa((len(rows)+size-1)/size))
	_ = json.NewEncoder(w).Encode(rows[min(len(rows), (page-1)*size):min(len(rows), page*size)])
}
