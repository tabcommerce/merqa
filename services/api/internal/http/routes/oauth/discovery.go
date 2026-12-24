// Package oauth serves public, cookie-independent endpoints on the Admin host.
package oauth

import (
	"encoding/json"
	"net/http"
	"strings"

	"tabcommerce.io/api/internal/modules/integrations"
)

const DiscoveryPath = "/.well-known/oauth-authorization-server"

func Discovery(origin string) http.HandlerFunc {
	iss := strings.TrimSuffix(origin, "/")
	doc, err := json.Marshal(map[string]any{
		"jwks_uri":                                       iss + JWKSPath,
		"id_token_signing_alg_values_supported":          []string{"EdDSA"},
		"issuer":                                         iss,
		"authorization_endpoint":                         iss + "/oauth/authorize",
		"token_endpoint":                                 iss + "/api/oauth/token",
		"revocation_endpoint":                            iss + "/api/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token", TokenExchangeGrant},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               integrations.OwnerScopes,
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
		"merqa": map[string]any{
			"manifest_version": 1,

			"api_base":        iss + "/api/public/v1",
			"support_pending": iss + "/api/public/v1/support/pending",
			"owner_mcp":       iss + "/mcp",
		},
	})
	return func(w http.ResponseWriter, r *http.Request) {
		if iss == "" || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Write(doc)
	}
}

const ProtectedPath = "/.well-known/oauth-protected-resource/mcp"

func ProtectedResource(origin string) http.HandlerFunc {
	iss := strings.TrimSuffix(origin, "/")
	return func(w http.ResponseWriter, r *http.Request) {
		if iss == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": iss + "/mcp", "authorization_servers": []string{iss}, "bearer_methods_supported": []string{"header"}, "scopes_supported": integrations.OwnerScopes})
	}
}
