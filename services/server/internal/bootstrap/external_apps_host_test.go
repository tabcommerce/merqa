package bootstrap

import (
	"strings"
	"testing"
)

func TestExternalAppEndpointsAnswerOnAdminHostOnly(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "admin.test"})
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/oauth/authorize", "/api/v1/external-apps/directory", "/api/v1/external-apps/directory/icons/example", "/api/v1/external-apps/lookup", "/api/v1/external-apps/authorizations/preview", "/api/v1/external-apps/authorizations", "/api/oauth/token", "/api/oauth/revoke"} {
		method, body := "POST", "api"
		if path[1] != 'a' || strings.HasPrefix(path, "/api/v1/external-apps/directory") {
			method = "GET"
		}
		if path == "/oauth/authorize" {
			body = ""
		}
		s.check(t, s.main, []hostCase{{"shop.test", method, path, 404, ""}, {"admin.test", method, path, 200, body}})
	}
}
