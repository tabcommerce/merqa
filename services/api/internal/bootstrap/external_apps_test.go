package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/http/identity"
)

func TestConsentRefusesCrossOriginWrite(t *testing.T) {
	f := newStoreFixture(t)
	for suffix, method := range map[string]string{"authorizations": "POST", "authorizations/preview": "POST", "lookup": "POST", "00000000-0000-4000-8000-000000000001": "PUT", "00000000-0000-4000-8000-000000000001/uninstall": "POST"} {
		req := httptest.NewRequest(method, "/api/v1/external-apps/"+suffix, strings.NewReader("{}"))
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: f.session.Token})
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, req)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "cross_origin_request") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
