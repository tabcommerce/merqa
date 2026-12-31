package bootstrap

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	platformhttp "tabcommerce.io/platform/http"
)

const testShop = "https://shop.test"
const testTheme = "4aca3fb0-3c0d-46b4-a16b-b806568956aa"

func TestSingleOrigin(t *testing.T) {
	for k, v := range map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "PREVIEW_ORIGIN": testShop, "ADMIN_ORIGIN": testShop, "STOREFRONT_ORIGIN": "https://{handle}.shop.test", "PREVIEW_DOMAIN": ""} {
		t.Setenv(k, v)
	}
	p, err := hostPolicyFromEnv("production")
	if err != nil {
		t.Fatal(err)
	}
	allowed := true
	p.single.access = func(ctx context.Context, login, theme string, start bool) (merchantTheme, error) {
		if !allowed || login != "owner" || theme != testTheme {
			return merchantTheme{}, http.ErrNoCookie
		}
		return merchantTheme{Token: "privatepreview", Name: "Base", Expires: time.Now().Add(time.Hour)}, nil
	}
	admin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/settings/apps" {
			q := r.URL.Query()
			if len(q) != 1 || len(q["client_id"]) != 1 {
				t.Error("incorrect install query")
			}
			w.Write([]byte(q.Get("client_id")))
			return
		}
		w.Write([]byte("admin " + r.URL.Path))
	})
	store := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Cookie"), "owner") {
			t.Error("admin credential reached theme")
		}
		w.Header().Set("Content-Type", "text/html")
		if v, ok := platformhttp.PreviewFrom(r.Context()); ok {
			w.Write([]byte("preview " + v.Token + " " + r.URL.Path))
			return
		}
		w.Write([]byte("live"))
	})
	h := byHost(p, admin, store, nil, nil)
	call := func(method, path, cookie string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, testShop+path, nil)
		r.Header.Set("Origin", testShop)
		r.Header.Set("Cookie", cookie)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		h.ServeHTTP(w, r)
		return w
	}
	const login = "__Host-merqa_session=owner"
	for _, path := range []string{"/api/v1/integrations", "/api/v1/integrations/123/rotate", "/api/v1/payment-enrollments/stripe/live/activate"} {
		if w := call("POST", path, login); w.Code != 403 || !strings.Contains(w.Body.String(), "reauth_required") {
			t.Errorf("unguarded %s: %d", path, w.Code)
		}
	}
	if w := call("POST", "/api/v1/payment-enrollments/stripe/live/status", login); w.Code != 200 {
		t.Error("status required reauthentication")
	}
	p.single.confirm = func(_ context.Context, token, password string) error {
		if token == "owner" && password == "secret" {
			return nil
		}
		return http.ErrNoCookie
	}
	for _, tc := range []struct {
		origin, password string
		status           int
	}{{testShop, "wrong", 403}, {"https://other.test", "secret", 403}, {testShop, "secret", 200}} {
		r := httptest.NewRequest("POST", testShop+"/api/v1/integrations", nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Cookie", login)
		r.SetBasicAuth("confirm", tc.password)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("confirmation response %d, want %d", w.Code, tc.status)
		}
	}
	for path, want := range map[string]string{"/": "live", "/admin": "admin /", "/admin/orders": "admin /orders", "/api/v1/themes": "admin /api/v1/themes", "/api/storefront/v1/cart": "live", "/administrator": "live", "/admin/assets/index-ab12.js": "admin /assets/index-ab12.js"} {
		if got := call("GET", path, login).Body.String(); got != want {
			t.Errorf("%s got %s", path, got)
		}
	}
	const client = "https://apps.test/hello.json?v=2&scope=bad+%20"
	install := "/settings/apps?client_id=" + url.QueryEscape(client)
	for _, cookie := range []string{"", login} {
		if got := call("GET", "/admin"+install, cookie).Body.String(); got != client {
			t.Errorf("admin received %q", got)
		}
		if got := call("GET", install, cookie).Body.String(); got != "live" {
			t.Errorf("wrong storefront dispatch %q", got)
		}
	}
	target := "/products/test?variant=2&preview_theme_id=" + testTheme
	if w := call("GET", target, login); w.Code != 403 {
		t.Fatalf("unrequested switch: %d", w.Code)
	}
	w := call("POST", "/admin/preview?theme="+testTheme, login)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("start: %d", w.Code)
	}
	pending := w.Result().Cookies()[0].String()
	w = call("GET", target, login+"; "+pending)
	if w.Code != 303 || w.Header().Get("Location") != "/products/test?variant=2" {
		t.Fatalf("redirect %d %v", w.Code, w.Header())
	}
	var active string
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-merqa_preview" {
			active = c.Name + "=" + c.Value
		}
	}
	if active == "" {
		t.Fatal("missing active preview")
	}
	if w = call("GET", target, login+"; "+pending); w.Code != 403 {
		t.Fatal("replayed pending preview")
	}
	for _, path := range []string{"/", "/products/test", "/cart", "/checkout"} {
		w = call("GET", path, login+"; "+active)
		if !strings.Contains(w.Body.String(), "preview privatepreview "+path) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w = call("GET", "/__preview/other/checkout", login+"; "+active); !strings.Contains(w.Body.String(), "preview other /checkout") || !strings.Contains(strings.Join(w.Header().Values("Content-Security-Policy"), ","), "sandbox allow-scripts") {
		t.Fatal("canvas not isolated")
	} else if strings.Contains(strings.Join(w.Header().Values("Content-Security-Policy"), ","), "frame-ancestors 'none'") {
		t.Fatal("editor cannot frame the canvas")
	}
	if call("GET", "/products/test", "").Body.String() != "live" {
		t.Fatal("visitor inherited preview")
	}
	if call("POST", "/api/storefront/v1/checkout", login+"; "+active).Code != 403 {
		t.Fatal("checkout write")
	}
	allowed = false
	if call("POST", "/api/storefront/v1/cart/items", login+"; "+active).Code != 403 {
		t.Fatal("revoked preview fell through")
	}
	if call("GET", "/", login+"; "+active).Body.String() != "live" {
		t.Fatal("revoked preview remained active")
	}
}

func TestShopScriptPolicy(t *testing.T) {
	s := newSingleOrigin(testShop)
	for _, tc := range []struct {
		policy, want string
		status       int
	}{
		{"", "script-src https://shop.test/", 200},
		{"default-src 'none'; script-src 'self' https://js.stripe.com https://*.js.stripe.com; style-src 'self'", "script-src https://js.stripe.com", 200},
		{"default-src 'none'; script-src 'nonce-test'; style-src 'nonce-test'", "", 401},
		{"sandbox allow-scripts; default-src 'none'; script-src 'sha256-test'", "", 200},
	} {
		w := httptest.NewRecorder()
		h := w.Header()
		h.Set("Content-Type", "text/html")
		if tc.policy != "" {
			h.Set("Content-Security-Policy", tc.policy)
		}
		(&storeWriter{ResponseWriter: w, s: s}).WriteHeader(tc.status)
		extra := strings.TrimPrefix(strings.Join(h.Values("Content-Security-Policy"), " "), tc.policy)
		if !strings.Contains(extra, tc.want) || tc.want == "" && strings.Contains(extra, "script-src") || strings.Contains(extra, "'unsafe-inline'") || strings.Contains(extra, "script-src 'self'") || tc.policy == "" && strings.Contains(extra, "stripe.com") {
			t.Fatalf("script policy for %q: %s", tc.policy, extra)
		}
	}
}

func TestScriptSourcesMatchRenderedAssets(t *testing.T) {
	url := "/assets/" + strings.Repeat("a", 64) + "/fit.js"
	policy := newSingleOrigin(testShop).storeScripts([]string{url, "/assets/other.js", url + "; script-src *", "https://other.test" + url}, nil)
	if strings.Count(policy, "fit.js") != 1 || !strings.Contains(policy, testShop+url) || strings.Contains(policy, "other") || strings.Contains(policy, "*") {
		t.Fatal(policy)
	}
}

func TestSandboxResources(t *testing.T) {
	p := hostPolicy{single: newSingleOrigin(testShop)}
	p.single.grants["handle"] = previewGrant{merchantTheme: merchantTheme{Token: "privatepreview", Sandbox: true, Expires: time.Now().Add(time.Hour)}, resources: "isolated"}
	store := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		preview, ok := platformhttp.PreviewFrom(r.Context())
		if !ok || preview.Token != "privatepreview" || preview.Resources != "/__preview-resources/isolated" || r.Header.Get("Cookie") != "" {
			t.Fatal("broken resource isolation")
		}
		w.WriteHeader(200)
	})
	req := func(method, resource string) int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, testShop+"/__preview-resources/isolated"+resource, nil)
		r.Header.Set("Cookie", "__Host-merqa_session=owner; merqa_cart_preview_example=buyer")
		p.routeShop(w, r, http.NotFoundHandler(), store)
		return w.Code
	}
	const media = "/media/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/image.webp"
	if req("GET", media) != 200 || req("GET", "/api/storefront/v1/cart") != 200 {
		t.Fatal("missing preview resources")
	}
	for _, path := range []string{"/", "/admin", "/api/v1/account", "/checkout", "/media/../admin"} {
		if req("GET", path) == 200 {
			t.Errorf("resource ticket authorized %s", path)
		}
	}
	if req("POST", "/api/storefront/v1/cart") == 200 {
		t.Fatal("write through resource URL")
	}
	delete(p.single.grants, "handle")
	if req("GET", media) == 200 {
		t.Fatal("resource ticket survived exit")
	}
}
