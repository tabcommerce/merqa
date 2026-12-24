package bootstrap

import (
	"strings"
	"testing"
)

func TestExternalAppEndpointsAnswerOnCanonicalHostOnly(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test,alias.test"})
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/oauth/authorize", "/api/v1/external-apps/directory", "/api/v1/external-apps/directory/icons/example", "/api/v1/external-apps/lookup", "/api/v1/external-apps/authorizations/preview", "/api/v1/external-apps/authorizations", "/api/oauth/token", "/api/oauth/revoke", "/api/oauth/jwks", "/api/v1/external-apps/entries", "/api/v1/external-apps/workspace", "/api/v1/external-apps/extensions", "/api/v1/external-apps/placements/checkout", "/api/v1/external-apps/example/launch", "/api/v1/external-apps/example/release"} {
		code := 200
		method, body := "POST", "api"
		if path == "/api/oauth/jwks" || path == "/api/v1/external-apps/entries" || path[1] != 'a' || strings.HasPrefix(path, "/api/v1/external-apps/directory") || strings.HasSuffix(path, "/workspace") || strings.HasSuffix(path, "/extensions") {
			method = "GET"
		}
		if path == "/oauth/authorize" {
			body = ""
			code = 303
		}
		s.check(t, s.main, []hostCase{{"alias.test", method, path, 404, ""}, {"shop.test", method, path, code, body}})
	}
}
