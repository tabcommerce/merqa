package publicapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	platformhttp "tabcommerce.io/platform/http"
)

func TestNewReadsRequireExistingScopes(t *testing.T) {
	h := customersHarness(t)
	customer := h.token("customers.read")
	order := h.token("orders.read")
	for path, key := range map[string]string{
		"/orders/42": customer, firstWindow: customer, "/orders/42/refunds": customer,
		"/customers": order, "/customers/" + testCustomerIDs.ID("ada@example.test"): order,
	} {
		if w := h.call("GET", path, "", key); w.Code != 403 || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if w := h.call("GET", path, "", ""); w.Code != 401 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

func TestCustomerListIsMinimized(t *testing.T) {
	h := customersHarness(t)
	key := h.token("customers.read")
	id := seedCustomer(t, h, "z@example.test", 1)
	seedCustomer(t, h, "a@example.test", 0)
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.customer_addresses(customer_id,kind,address1,phone,country_code)
 VALUES($1,'billing','B','must-not-leak','GB'),($1,'shipping','S','must-not-leak','GB')`, id); err != nil {
		t.Fatal(err)
	}
	type page = platformhttp.Connection[map[string]any]
	path := "/customers?per_page=1"
	first := readPublic[page](t, h, path, key)
	if len(first.Nodes) != 1 || !first.PageInfo.HasNextPage {
		t.Fatal(first)
	}
	n := first.Nodes[0]
	if len(n) != 4 || n["id"] != testCustomerIDs.ID("z@example.test") || n["email"] != "z@example.test" || n["name"] != "Ada L." || n["tags"] == nil {
		t.Fatal(n)
	}
	next := readPublic[page](t, h, path+"&cursor="+first.PageInfo.EndCursor, key)
	if len(next.Nodes) != 1 || next.PageInfo.HasNextPage || next.Nodes[0]["email"] != "a@example.test" {
		t.Fatal(next)
	}
	status, d, body := publicCustomer(t, h, n["id"].(string), key)
	if status != 200 || strings.Contains(body, "must-not-leak") || strings.Contains(body, "Secret St") {
		t.Fatal(body)
	}
	addresses, _ := json.Marshal(d["addresses"])
	if string(addresses) != `[{"address_1":"B","address_2":"","city":"","company":"","country":"GB","first_name":"","kind":"billing","last_name":"","postcode":"","state":""},{"address_1":"S","address_2":"","city":"","company":"","country":"GB","first_name":"","kind":"shipping","last_name":"","postcode":"","state":""}]` {
		t.Fatal(string(addresses))
	}
	for _, bad := range []string{"/customers?per_page=101", path + "&cursor=bad", "/customers?per_page=2&cursor=" + first.PageInfo.EndCursor} {
		if w := h.call("GET", bad, "", key); w.Code != 422 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestCustomerProfilesUseIndex(t *testing.T) {
	h := customersHarness(t)
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.customers(email) SELECT n::text||'@example.test' FROM generate_series(1,100000) n; ANALYZE commerce.customers`); err != nil {
		t.Fatal(err)
	}
	explainRead(t, h, "native_customers", "PublicCustomerProfiles", pgx.NamedArgs{"last_id": 85000, "page_size": 101}, "customers_pkey")
}
