package oauth

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiscoveryDocumentNeedsNoDatabase(t *testing.T) {
	const iss = "https://admin.test:8443"
	// Construct with only configuration. No session resolver or database is available.
	h := Discovery(iss + "/")
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", DiscoveryPath, nil)
	r.Header.Set("Cookie", "merqa_session=unknown")
	h.ServeHTTP(w, r)
	var doc map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	merqa, _ := doc["merqa"].(map[string]any)
	if doc["jwks_uri"] != iss+JWKSPath || !strings.Contains(w.Body.String(), TokenExchangeGrant) {
		t.Fatal("missing key set or token exchange")
	}
	if merqa["support_pending"] != iss+"/api/public/v1/support/pending" || merqa["owner_mcp"] != iss+"/mcp" || !strings.Contains(w.Body.String(), "support.read") || !strings.Contains(w.Body.String(), "support.reply") {
		t.Fatal("missing support discovery", w.Body.String())
	}
	if w.Code != 200 || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "public, max-age=3600" || doc["issuer"] != iss || doc["authorization_endpoint"] != iss+"/oauth/authorize" || doc["token_endpoint"] != iss+"/api/oauth/token" || doc["revocation_endpoint"] != iss+"/api/oauth/revoke" || strings.Contains(w.Body.String(), "store_id") || !strings.Contains(w.Body.String(), "orders.read") || !strings.Contains(w.Body.String(), `["S256"]`) {
		t.Fatal(w.Body.String())
	}
}

func TestProtectedMCP(t *testing.T) {
	const origin = "https://admin.example.org"
	w := httptest.NewRecorder()
	ProtectedResource(origin)(w, httptest.NewRequest("GET", ProtectedPath, nil))
	var doc struct {
		Resource             string
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if json.Unmarshal(w.Body.Bytes(), &doc) != nil || doc.Resource != origin+"/mcp" || len(doc.AuthorizationServers) != 1 || doc.AuthorizationServers[0] != origin {
		t.Fatal(w.Body.String())
	}
}
