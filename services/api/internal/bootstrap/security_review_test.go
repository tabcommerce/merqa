package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/http/identity"
)

// The existing case sends Sec-Fetch-Site: cross-site only. The realistic attackers
// are the storefront on a sibling subdomain or another port, which the session
// cookie accompanies, and a browser that sends Origin without Fetch Metadata.
func TestReviewConsentRefusesSiblingOrigins(t *testing.T) {
	f := newStoreFixture(t)
	call := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "https://admin.test"+path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: f.session.Token})
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, req)
		return w
	}
	const decide = "/api/v1/external-apps/authorizations"
	for _, h := range []map[string]string{
		{"Sec-Fetch-Site": "same-site"},
		{"Sec-Fetch-Site": "same-site", "Origin": "https://admin.test:8443"},
		{"Sec-Fetch-Site": "same-site", "Origin": "https://admin.test"},
		{"Origin": "https://shop.test"},
		{"Origin": "https://admin.test:8443"},
		{"Origin": "null"},
	} {
		if w := call(decide, h); w.Code != 403 || !strings.Contains(w.Body.String(), "cross_origin_request") {
			t.Errorf("%v: %d %s", h, w.Code, w.Body.String())
		}
	}
	// The console itself passes the check and fails on the empty body only.
	if w := call(decide, map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://admin.test"}); w.Code != 422 {
		t.Fatal("same origin", w.Code, w.Body.String())
	}
	// The bypass for the two OAuth endpoints covers no neighbouring path.
	for _, path := range []string{"/api/oauth/token/", "/api/oauth/other", "/api/oauth"} {
		if w := call(path, map[string]string{"Sec-Fetch-Site": "cross-site"}); w.Code != 403 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

// The owner's console session is not a credential of the public API, and an app's
// token is none of the Admin API.
func TestReviewSessionAndAppTokenAreNotInterchangeable(t *testing.T) {
	f := newStoreFixture(t)
	token := "mq_at_" + strings.Repeat("x", 43)
	if _, err := f.db.Exec(t.Context(), `WITH k AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256($1),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'{products.read}',id,sha256('family'),sha256('refresh') FROM k`, []byte(token)); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, bearer string, session bool) int {
		req := httptest.NewRequest(method, path, strings.NewReader(""))
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if session {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: f.session.Token})
		}
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, req)
		return w.Code
	}
	if code := call("GET", "/api/public/v1/identity", token, false); code != 200 {
		t.Fatal("app token", code)
	}
	if code := call("GET", "/api/public/v1/identity", "", true); code != 401 {
		t.Error("session admitted to the public API", code)
	}
	for _, path := range []string{"/api/v1/external-apps", "/api/v1/integrations", "/api/v1/team"} {
		if code := call("GET", path, token, false); code != 401 {
			t.Error("app token admitted to", path, code)
		}
	}
}
