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
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test,alias.test"})
	s.check(t, s.main, []hostCase{{"shop.test", "POST", "/mcp", 200, "api"}, {"alias.test", "POST", "/mcp", 404, ""}})
	r := httptest.NewRequest("POST", "https://alias.test/mcp", nil)
	r.Header.Set("X-Forwarded-Host", "shop.test")
	w := httptest.NewRecorder()
	s.main.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}

}

func TestAdminMCPClient(t *testing.T) {
	e := startEngine(t)
	var key struct{ Token string }
	// Seed the test-only-password fixture through the same hash format as SignIn.
	e.exec("UPDATE users SET password_hash=$1 WHERE email='owner@example.test'", `$argon2id$v=19$m=19456,t=2,p=1$6CiV9xj6RrnszbhmTZ/5YQ$l46HcsMk3midKozZeczbjnnJ7f5eJwh29vgO9TA/Tuk`)
	raw, err := json.Marshal(map[string]any{"id": uuid.NewString(), "name": "MCP test", "scopes": []string{"products.read"}, "expires_at": time.Now().Add(48 * time.Hour).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	confirm := httptest.NewRequest("POST", "/", nil)
	confirm.SetBasicAuth("confirm", "test-only-password")
	confirm.Header.Set("Cookie", "merqa_session="+e.session)
	confirm.Header.Set("Content-Type", "application/json")
	confirm.Header.Set("Origin", e.issuer)
	confirm.Header.Set("Sec-Fetch-Site", "same-origin")
	response, result := e.request("POST", "", "/api/v1/integrations", confirm.Header, string(raw))
	if response.StatusCode/100 != 2 || json.Unmarshal([]byte(result), &struct {
		Data any `json:"data"`
	}{&key}) != nil || key.Token == "" {
		var failure struct{ Error struct{ Code string } }
		_ = json.Unmarshal([]byte(result), &failure)
		t.Fatalf("confirmed integration creation failed: %d %s", response.StatusCode, failure.Error.Code)
	}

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
