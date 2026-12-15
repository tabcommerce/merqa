package bootstrap

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAdminMCPHostBoundary(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "admin.test"})
	s.check(t, s.main, []hostCase{{"shop.test", "POST", "/mcp", 404, ""}, {"admin.test", "POST", "/mcp", 200, "api"}})
	r := httptest.NewRequest("POST", "https://shop.test/mcp", nil)
	r.Header.Set("X-Forwarded-Host", "admin.test")
	w := httptest.NewRecorder()
	s.main.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	s = newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "shop.test", "MERQA_ADMIN_LISTEN_ADDR": "127.0.0.1:0"})
	s.check(t, s.main, []hostCase{{"shop.test", "POST", "/mcp", 404, ""}})
	s.check(t, s.admin, []hostCase{{"shop.test:8443", "POST", "/mcp", 200, "api"}})
}

func TestAdminMCPClient(t *testing.T) {
	e := startEngine(t)
	var key struct{ Token string }
	e.admin("POST", "integrations", map[string]any{"id": uuid.NewString(), "name": "MCP test", "scopes": []string{"products.read"}, "expires_at": time.Now().Add(48 * time.Hour).UTC()}, &key)
	hdr := http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}, "Authorization": {"Bearer " + key.Token}}
	for _, step := range []struct{ msg, want string }{
		{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"agent","version":"1"}}}`, "protocolVersion"},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, "list_products"},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_identity","arguments":{}}}`, e.id.String()},
	} {
		res, body := e.request("POST", "", "/mcp", hdr, step.msg)
		if res.StatusCode != 200 || !json.Valid([]byte(body)) || !strings.Contains(body, step.want) || strings.Contains(body, key.Token) {
			t.Fatalf("MCP response %d: missing %s", res.StatusCode, step.want)
		}
		if step.want == e.id.String() && (!strings.Contains(body, "structuredContent") || !strings.Contains(body, `"text"`)) {
			t.Fatal("missing dual output")
		}
	}
}
