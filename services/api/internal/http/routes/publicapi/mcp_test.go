package publicapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/integrations"
)

const discover = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`

func (h *publicHarness) rpc(key, body string, headers ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || (key != "" && strings.Contains(w.Body.String(), key)) {
		h.t.Fatalf("unsafe MCP response %d", w.Code)
	}
	return w
}

func invoke(name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
}

func (h *publicHarness) tool(key, name, args string, ok bool) string {
	h.t.Helper()
	w := h.rpc(key, invoke(name, args))
	var b struct {
		Error  any
		Result struct {
			IsError           bool
			StructuredContent json.RawMessage
			Content           []struct{ Text string }
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &b) != nil || (b.Error == nil && !b.Result.IsError) != ok {
		h.t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
	}
	if ok && (len(b.Result.Content) != 1 || !json.Valid([]byte(b.Result.Content[0].Text)) || len(b.Result.StructuredContent) == 0) {
		h.t.Fatalf("missing result for %s", name)
	}
	return string(b.Result.StructuredContent)
}

func TestMCPChallenge(t *testing.T) {
	h := newPublicHarness(t, nil)
	w := h.rpc("", discover)
	if w.Code != 401 || !strings.Contains(w.Header().Get("WWW-Authenticate"), `resource_metadata="https://admin.example.test/.well-known/oauth-protected-resource/mcp"`) {
		t.Fatal("missing configured resource metadata")
	}
	w = h.rpc(h.token("products.read"), invoke("list_pending_support", "{}"))
	challenge := w.Header().Get("WWW-Authenticate")
	if w.Code != 403 || !strings.Contains(challenge, `error="insufficient_scope"`) || !strings.Contains(challenge, `scope="support.read"`) {
		t.Fatal("missing scope challenge", w.Code, challenge)
	}
}

func TestMCPAccess(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("products.read")
	for _, tc := range []struct {
		key     string
		status  int
		headers []string
	}{
		{"", 401, nil}, {"mq_api_" + strings.Repeat("x", 43), 401, nil}, {"mq_at_" + strings.Repeat("x", 43), 401, nil},
		{key, 403, []string{"Cookie", "merqa_session=fake"}}, {key, 403, []string{"Origin", "https://shop.test"}}, {key, 400, []string{"X-Merqa-Store", "other"}}, {key, 415, []string{"Content-Type", "text/plain"}},
	} {
		if w := h.rpc(tc.key, discover, tc.headers...); w.Code != tc.status {
			t.Fatalf("status %d want %d", w.Code, tc.status)
		}
	}
	if w := h.rpc(key, strings.Repeat("x", 1<<20+1)); w.Code != 413 {
		t.Fatal(w.Code)
	}
	for _, m := range []string{"GET", "DELETE", "OPTIONS"} {
		w := httptest.NewRecorder()
		h.router.ServeHTTP(w, httptest.NewRequest(m, "/mcp", nil))
		if w.Code != 405 {
			t.Fatal(m, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, httptest.NewRequest("POST", "/mcp?store_id=other", nil))
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}

func TestMCPScopeLifecycle(t *testing.T) {
	h := newPublicHarness(t, nil)
	key, id := h.credential("products.read", "products.write")
	if !strings.Contains(h.rpc(key, discover).Body.String(), "create_product_draft") {
		t.Fatal("missing authorized tool")
	}
	c, err := h.tokens.Update(t.Context(), h.user, h.store, id, integrations.UpdateRequest{ExpectedRevision: 1, Name: "read only", Scopes: []string{"products.read"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.rpc(key, discover).Body.String(), "create_product_draft") {
		t.Fatal("stale grant")
	}
	if w := h.rpc(key, invoke("create_product_draft", `{"name":"no","idempotency_key":"abcdefghijklmnop"}`)); w.Code != 403 {
		t.Fatal("stale call", w.Code)
	}
	rotated, err := h.tokens.Rotate(t.Context(), h.user, h.store, id, integrations.RotateRequest{ExpectedRevision: c.Revision, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if h.rpc(key, discover).Code != 401 || h.rpc(rotated.Token, discover).Code != 200 {
		t.Fatal("rotation")
	}
	if err = h.tokens.Revoke(t.Context(), h.user, h.store, id); err != nil || h.rpc(rotated.Token, discover).Code != 401 {
		t.Fatal("revocation", err)
	}
}

func TestMCPBotProtocol(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("products.read")
	w := h.rpc(key, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"bot","version":"1"},"capabilities":{}}}`)
	if w.Code != 200 || w.Header().Get("Mcp-Session-Id") != "" || !strings.Contains(w.Body.String(), "protocolVersion") {
		t.Fatalf("initialize %d %s", w.Code, w.Body.String())
	}
	if w = h.rpc(key, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != 202 {
		t.Fatal(w.Code)
	}
	if w = h.rpc(key, discover, "MCP-Protocol-Version", "invalid"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w = h.rpc(key, discover); !strings.Contains(w.Body.String(), `"readOnlyHint":true`) || strings.Contains(w.Body.String(), "get_customer") {
		t.Fatal("discovery", w.Body.String())
	}
	h.tool(key, "get_identity", "{}", true)
	rows, err := h.tokens.Requests(t.Context(), h.user, h.store)
	if err != nil || len(rows) == 0 || rows[0].Operation != "mcp.get_identity" || rows[0].Status != 200 {
		t.Fatal(rows, err)
	}
}

func TestMCPReadTools(t *testing.T) {
	h := newPublicHarness(t, func(context.Context, uuid.UUID) ([]publicapi.Market, error) { return nil, nil })
	key := h.token(integrations.OwnerScopes...)
	var list struct {
		Result struct {
			Tools []struct {
				Name        string
				Annotations struct{ ReadOnlyHint bool }
			}
		}
	}
	if err := json.Unmarshal(h.rpc(key, discover).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Result.Tools) != 72 {
		t.Fatalf("incomplete catalog: %d", len(list.Result.Tools))
	}
	for _, tool := range list.Result.Tools {
		if tool.Annotations.ReadOnlyHint != (strings.HasPrefix(tool.Name, "list_") || strings.HasPrefix(tool.Name, "get_") || strings.HasPrefix(tool.Name, "search_") || tool.Name == "support_metrics" || tool.Name == "support_activity" || tool.Name == "filter_support_conversations" || tool.Name == "support_report") {
			t.Fatal(tool.Name)
		}
	}
	seedCustomer(t, h, "shopper@example.test", 1)
	for _, name := range []string{"get_identity", "get_shop", "list_products", "list_orders", "list_customers", "list_markets", "list_inventory", "list_discounts", "list_collections"} {
		h.tool(key, name, "{}", true)
	}
	h.tool(key, "list_products", `{"page":2,"per_page":1,"q":"lamp"}`, true)
	for _, args := range []string{`{"per_page":101}`, `{"store_id":42}`, `{"page":0}`, `{"Page":1}`, `{"q":true}`} {
		h.tool(key, "list_products", args, false)
	}
	h.tool(key, "get_product", "{}", false)
	h.tool(key, "send_request", `{"path":"/api/v1"}`, false)
}

func TestMCPDraftReplay(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("products.read", "products.write")
	const in = `{"idempotency_key":"draft-0123456789abcdef","name":"Lamp","regular_price":"25.00","sku":"LAMP"}`
	first := h.tool(key, "create_product_draft", in, true)
	again := h.tool(key, "create_product_draft", in, true)
	var item struct {
		Data struct {
			ID     int64
			Status string
		}
	}
	if json.Unmarshal([]byte(first), &item) != nil || item.Data.ID == 0 || item.Data.Status != "draft" || first != again {
		t.Fatal("replay failed", first, again)
	}
	h.tool(key, "create_product_draft", strings.Replace(in, "Lamp", "Box", 1), false)
	w := h.call("GET", fmt.Sprintf("/products/%d", item.Data.ID), "", key)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Lamp") {
		t.Fatal("REST read", w.Code)
	}
	var count int
	if err := h.db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.products WHERE title='Lamp'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	rows, err := h.tokens.Requests(t.Context(), h.user, h.store)
	if err != nil || len(rows) != 4 || rows[1].Status < 400 || rows[2].Operation != "mcp.create_product_draft" {
		t.Fatal(rows, err)
	}
}

func TestMCPWriteGuard(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token(integrations.OwnerScopes...)
	for _, field := range []string{`"status":"publish"`, `"payment":"x"`, `"store_id":1`, `"stock_quantity":9`} {
		h.tool(key, "create_product_draft", `{"idempotency_key":"abcde0123456789f","name":"No",`+field+"}", false)
	}
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,product_kind,status,manage_stock) VALUES(7,'Item','item','simple','draft',true)`); err != nil {
		t.Fatal(err)
	}
	h.tool(key, "set_inventory", `{"product_id":7,"expected_quantity":9,"quantity":2}`, false)
	h.tool(key, "set_inventory", `{"product_id":7,"expected_quantity":0,"quantity":4}`, true)
	h.tool(key, "set_inventory", `{"product_id":7,"expected_quantity":0,"quantity":3}`, false)
	if !strings.Contains(h.tool(key, "list_inventory", "{}", true), `"quantity":4`) {
		t.Fatal("stale quantity applied")
	}
	h.tool(key, "get_product", `{"product_id":7}`, true)
	h.tool(key, "list_variations", `{"product_id":7}`, true)
	for name, args := range map[string]string{"create_hidden_collection": `{"title":"New","idempotency_key":"abcdef0123456789"}`, "create_discount_draft": `{"code":"SPRING10","basis_points":1000,"starts_at":"2026-12-20T00:00:00Z","idempotency_key":"abcdef0123456789"}`} {
		first := h.tool(key, name, args, true)
		check := `"draft"`
		if name == "create_hidden_collection" {
			check = `"storefront_visible":false`
		}
		if !strings.Contains(first, check) || h.tool(key, name, args, true) != first {
			t.Fatal(name, first)
		}
	}
	var visible bool
	if err := h.db.QueryRow(t.Context(), `SELECT storefront_visible FROM commerce.collections WHERE title='New'`).Scan(&visible); err != nil || visible {
		t.Fatal("collection should be hidden", err)
	}
	var c struct {
		Data struct {
			Nodes []struct {
				ID      int64
				Version string
			}
		}
	}
	if err := json.Unmarshal([]byte(h.tool(key, "list_collections", "{}", true)), &c); err != nil || len(c.Data.Nodes) != 1 {
		t.Fatal(c, err)
	}
	item := c.Data.Nodes[0]
	h.tool(key, "get_collection", fmt.Sprintf(`{"collection_id":%d}`, item.ID), true)
	args := fmt.Sprintf(`{"product_ids":[7],"collection_id":%d,"included":true,"expected_version":%q}`, item.ID, item.Version)
	h.tool(key, "set_collection_membership", args, true)
	h.tool(key, "set_collection_membership", strings.Replace(args, "true", "false", 1), false)
	if !strings.Contains(h.tool(key, "list_product_collections", `{"product_id":7}`, true), `"included":true`) {
		t.Fatal("stale membership write")
	}
	var d struct {
		Data struct{ Nodes []struct{ ID int64 } }
	}
	if err := json.Unmarshal([]byte(h.tool(key, "list_discounts", "{}", true)), &d); err != nil || len(d.Data.Nodes) != 1 {
		t.Fatal(d, err)
	}
	h.tool(key, "get_discount", fmt.Sprintf(`{"discount_id":%d}`, d.Data.Nodes[0].ID), true)
}

func TestMCPCustomerVersion(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("customers.read", "customers.write", "orders.read")
	seedCustomer(t, h, "user@example.test", 1)
	id := testCustomerIDs.ID("user@example.test")
	var profile struct{ Data struct{ Version string } }
	read := fmt.Sprintf(`{"customer_id":%q}`, id)
	if err := json.Unmarshal([]byte(h.tool(key, "get_customer", read, true)), &profile); err != nil {
		t.Fatal(err)
	}
	args := fmt.Sprintf(`{"customer_id":%q,"expected_version":%q,"add":["vip"],"remove":[]}`, id, profile.Data.Version)
	h.tool(key, "update_customer_tags", args, true)
	h.tool(key, "update_customer_tags", strings.Replace(args, "vip", "stale", 1), false)
	data := h.tool(key, "get_customer", read, true)
	if strings.Contains(data, "stale") || !strings.Contains(data, "vip") {
		t.Fatal("invalid tag state")
	}
	var orders struct {
		Data struct{ Nodes []struct{ ID int64 } }
	}
	if err := json.Unmarshal([]byte(h.tool(key, "list_orders", "{}", true)), &orders); err != nil || len(orders.Data.Nodes) != 1 {
		t.Fatal(err)
	}
	h.tool(key, "get_order", fmt.Sprintf(`{"order_id":%d}`, orders.Data.Nodes[0].ID), true)
}

func TestMCPLoopbackProxy(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("products.read")
	// Reverse proxy preserves the site's public Admin authority on a local listener.
	server := httptest.NewServer(h.router)
	defer server.Close()
	for _, host := range []string{"admin.example.test", "untrusted.example.test"} {
		r, err := http.NewRequestWithContext(t.Context(), "POST", server.URL+"/mcp", strings.NewReader(discover))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if (host == "admin.example.test" && res.StatusCode != 200) || (host != "admin.example.test" && res.StatusCode != 403) {
			t.Errorf("%s: %d", host, res.StatusCode)
		}
	}
}

func TestMCPQuotaAndExpiry(t *testing.T) {
	h := newPublicHarness(t, nil)
	key, id := h.credential("products.read")
	for range 2 {
		a, err := h.tokens.Begin(t.Context(), key, "products.read", "integrationGetProduct", uuid.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.tokens.Finish(t.Context(), a, 200)
	}
	if w := h.rpc(key, discover); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("quota", w.Code)
	}
	if _, err := h.db.Exec(t.Context(), `UPDATE integration_tokens SET created_at=now()-interval '3 days',expires_at=now()-interval '1 day' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if w := h.rpc(key, discover); w.Code != 401 {
		t.Fatal("expiry", w.Code)
	}
}

// A direct call may come from a client with a stale capability list. Refuse
// the missing grant at the same admission boundary as REST.
func TestMCPDirectScopeAndInvalidCommands(t *testing.T) {
	h := newPublicHarness(t, nil)
	reader := h.token("products.read")
	writer := h.token("products.write")
	cmd := invoke("create_product_draft", `{"name":"Never","idempotency_key":"not-admitted-1234"}`)
	if w := h.rpc(reader, cmd); w.Code != 403 {
		t.Errorf("direct write: %d", w.Code)
	}
	if w := h.rpc(writer, invoke("list_products", "{}")); w.Code != 403 {
		t.Errorf("write scope implied read: %d", w.Code)
	}
	for _, bad := range []string{strings.Replace(cmd, `"id":4,`, "", 1), "[" + cmd + "," + cmd + "]", cmd + cmd} {
		if w := h.rpc(writer, bad); w.Code != 400 {
			t.Errorf("malformed command: %d", w.Code)
		}
	}
	var n int
	if err := h.db.QueryRow(t.Context(), `SELECT count(*) FROM commerce.products WHERE title='Never'`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
