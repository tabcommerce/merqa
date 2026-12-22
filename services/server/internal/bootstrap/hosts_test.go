package bootstrap

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "tabcommerce.io/api/serverruntime"
	platformhttp "tabcommerce.io/platform/http"
)

// service is a composed service's server that records what reached it.
type service struct {
	*http.Server
	hits    int
	cookies []string
}

func newService(name string, setCookie *http.Cookie) *service {
	s := &service{}
	s.Server = &http.Server{BaseContext: func(net.Listener) context.Context { return context.Background() }, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits++
		s.cookies = r.Header.Values("Cookie")
		if setCookie != nil {
			http.SetCookie(w, setCookie)
		}
		_, _ = w.Write([]byte(name))
	})}
	return s
}

type surfaces struct {
	api, store *service
	main       http.Handler
}

func newSurfaces(t *testing.T, env map[string]string) surfaces {
	t.Helper()
	for _, key := range []string{"MERQA_STOREFRONT_HOSTS", "ADMIN_ORIGIN", "PREVIEW_ORIGIN", "PREVIEW_DOMAIN", "FEEDS_PUBLIC_ORIGIN", "MERQA_UGC_HOST"} {
		t.Setenv(key, env[key])
	}
	hosts, err := hostPolicyFromEnv("production")
	if err != nil {
		t.Fatal(err)
	}
	console, err := adminFiles(adminDist(t))
	if err != nil {
		t.Fatal(err)
	}
	s := surfaces{
		// The API answers every request with a session cookie: whatever reaches it could sign in.
		api:   newService("api", &http.Cookie{Name: api.AdminCookieNames()[1], Value: "session", Path: "/", Secure: true, HttpOnly: true}),
		store: newService("storefront", nil),
	}
	admin := adminHandler(console, s.api.Server)
	feeds := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveWith(s.api.Server, w, r) })
	ping := func(context.Context) error { return nil }
	s.main = routes(context.Background(), ping, byHost(hosts, admin, storeHandler(s.store.Server, api.AdminCookieNames()), feeds, http.NotFoundHandler()))

	return s
}

type hostCase struct {
	host, method, path string
	code               int
	body               string
}

// check sends each case and reports the status, the body, and which service the request reached.
func (s surfaces) check(t *testing.T, h http.Handler, cases []hostCase) {
	t.Helper()
	for _, tc := range cases {
		s.api.hits, s.store.hits = 0, 0
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code || tc.body != "" && w.Body.String() != tc.body {
			t.Errorf("%s %s%s: %d %q, want %d %q", tc.method, tc.host, tc.path, w.Code, w.Body.String(), tc.code, tc.body)
		}
		if (s.api.hits > 0) != (tc.body == "api") || (s.store.hits > 0) != (tc.body == "storefront") {
			t.Errorf("%s %s%s reached api %d and storefront %d times", tc.method, tc.host, tc.path, s.api.hits, s.store.hits)
		}
		// The session cookie is set on the Admin's hosts only.
		if cookie := w.Header().Get("Set-Cookie"); (cookie != "") != (tc.body == "api") {
			t.Errorf("%s %s%s: Set-Cookie %q", tc.method, tc.host, tc.path, cookie)
		}
	}
}

func TestCanonicalShopRoutes(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test,*.stores.test", "FEEDS_PUBLIC_ORIGIN": "https://feeds.test"})
	s.check(t, s.main, []hostCase{
		{"shop.test", "GET", "/", 200, "storefront"},
		{"shop.test", "GET", "/products/tee", 200, "storefront"},
		{"shop.test", "GET", "/admin", 200, "shell"},
		{"shop.test", "GET", "/admin/products", 200, "shell"},
		{"shop.test", "GET", "/admin/assets/x.js", 200, "asset"},
		{"shop.test", "GET", "/admin/api/v1/account", 404, ""},
		{"shop.test", "GET", "/assets/hash/image.jpg", 200, "storefront"},
		{"shop.test", "POST", "/api/storefront/v1/cart", 200, "storefront"},
		{"shop.test", "POST", "/api/v1/account/sign-in", 200, "api"},
		{"shop.test", "GET", "/wp-json/wc/v3/orders", 200, "api"},
		{"shop.test", "POST", "/auth/host", 200, "api"},
		{"shop.test", "GET", "/api/bridge", 404, ""},
		{"shop.test", "GET", "/media/hash/image", 200, "storefront"},
		{"demo.stores.test", "GET", "/", 200, "storefront"},
		{"demo.stores.test", "GET", "/admin", 404, ""},
		{"demo.stores.test", "GET", "/api/v1/account", 404, ""},
		{"feeds.test", "GET", "/f/token/file.xml", 200, "api"},
		{"admin.test", "GET", "/admin", 421, ""},
		{"shop.test:8443", "GET", "/admin", 421, ""},
		{"shop.test:9443", "GET", "/checkout", 421, ""},
		{"unknown.test", "GET", "/healthz", 204, ""},
		{"unknown.test", "GET", "/readyz", 200, ""},
		{"unknown.test", "GET", "/api/v1/account", 421, ""},
	})
}
func TestStorefrontNeverSeesAdminCookies(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test"})
	for _, tc := range []struct {
		sent []string
		seen string
	}{
		{[]string{`cart=1; __Host-merqa_session=s; merqa_session=d; other="q r"; __Host-merqa_enrollment=e`}, `cart=1; other="q r"`},
		{[]string{"__Host-merqa_session=s", "cart=1"}, "cart=1"},
		{[]string{" merqa_session =s"}, ""},
		{[]string{"cart=1;  wishlist=2"}, "cart=1;  wishlist=2"}, // untouched without an Admin cookie
		{nil, ""},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = "shop.test"
		r.Header["Cookie"] = tc.sent
		w := httptest.NewRecorder()
		s.main.ServeHTTP(w, r)
		if got := strings.Join(s.store.cookies, "|"); w.Code != 200 || got != tc.seen {
			t.Errorf("sent %q: storefront saw %q, want %q", tc.sent, got, tc.seen)
		}
	}
	// The Admin's own requests keep them.
	r := httptest.NewRequest("GET", "/api/v1/account", nil)
	r.Host = "shop.test"
	r.Header.Set("Cookie", "__Host-merqa_session=s")
	s.main.ServeHTTP(httptest.NewRecorder(), r)
	if got := strings.Join(s.api.cookies, "|"); got != "__Host-merqa_session=s" {
		t.Errorf("api saw %q", got)
	}
}

func TestHostPolicyConfiguration(t *testing.T) {
	t.Setenv("ADMIN_ORIGIN", "https://shop.test")
	for _, bad := range []string{"", "other.test", "shop.test:8443", "*.test", "https://shop.test", "shop.test/path", "shop.*.test"} {
		t.Setenv("MERQA_STOREFRONT_HOSTS", bad)
		if _, err := hostPolicyFromEnv("production"); err == nil {
			t.Error("accepted", bad)
		}
	}
	t.Setenv("MERQA_STOREFRONT_HOSTS", "shop.test")
	for _, bad := range []string{"https://other.test", "https://shop.test:9443", "https://{token}.test"} {
		t.Setenv("PREVIEW_ORIGIN", bad)
		if _, err := hostPolicyFromEnv("production"); err == nil {
			t.Error("accepted", bad)
		}
	}
}
func TestForwardedHostIsNotRead(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test"})
	r := httptest.NewRequest("GET", "https://other.test/admin", nil)
	r.Header.Set("X-Forwarded-Host", "shop.test")
	w := httptest.NewRecorder()
	s.main.ServeHTTP(w, r)
	if w.Code != 421 {
		t.Fatal(w.Code)
	}
}
func TestUGCHostMustBeDedicated(t *testing.T) {
	t.Setenv("MERQA_STOREFRONT_HOSTS", "shop.test,*.stores.test")
	t.Setenv("FEEDS_PUBLIC_ORIGIN", "https://feeds.test")
	for _, host := range []string{"shop.test", "x.stores.test", "feeds.test", "*.test", "https://ugc.test", "ugc.test:443", "ugc.test,other.test", "127.1"} {
		t.Setenv("MERQA_UGC_HOST", host)
		if _, err := hostPolicyFromEnv("production"); err == nil {
			t.Error(host)
		}
	}
	t.Setenv("MERQA_UGC_HOST", "ugc.test")
	p, err := hostPolicyFromEnv("production")
	if err != nil || p.surface("ugc.test") != ugcSurface {
		t.Fatal(err)
	}
}
func TestCanvasIsolation(t *testing.T) {
	t.Setenv("MERQA_STOREFRONT_HOSTS", "shop.test")
	t.Setenv("ADMIN_ORIGIN", "https://shop.test")
	p, err := hostPolicyFromEnv("production")
	if err != nil {
		t.Fatal(err)
	}
	server := newService("preview", nil)
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap, ok := platformhttp.PreviewFrom(r.Context())
		if !ok || cap.Token != "abc" || r.URL.Path != "/cart/" || r.RequestURI != "/cart/?x=1" || r.Header.Get("Cookie") != "" {
			t.Errorf("wrong scope %v %q %q", ok, r.RequestURI, r.Header.Get("Cookie"))
		}
		w.WriteHeader(200)
	})
	store := storeHandler(server.Server, api.AdminCookieNames())
	for _, tc := range []struct {
		authority, path string
		want            int
	}{
		{"shop.test", "/__preview/abc/cart/?x=1", 200},
		{"shop.test", "/__preview/abc/admin", 404},
		{"shop.test", "/__preview/abc/api/v1/themes", 404},
		{"shop.test", "/__preview/abc/api/public/v1/foo", 404},
		{"shop.test", "/__preview/abc/%2e%2e/cart/", 404},
		{"shop.test", "/__preview/abc/%2fadmin", 404},
		{"shop.test:9444", "/__preview/abc/cart/", 421},
		{"admin.test", "/__preview/abc/cart/", 421},
	} {
		r := httptest.NewRequest("GET", "https://"+tc.authority+tc.path, nil)
		r.Header.Set("Cookie", "merqa_session=a; __Host-merqa_cart=b; __Host-merqa_customer=c; __Host-merqa_storefront_access=d")
		w := httptest.NewRecorder()
		p.servePreview(store, w, r)
		if w.Code != tc.want {
			t.Errorf("%s %d", tc.path, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "https://shop.test:9443/__preview/abc/cart/", nil)
	w := httptest.NewRecorder()
	byHost(p, nil, store, nil, nil).ServeHTTP(w, r)
	if w.Code != 421 {
		t.Errorf("spoofed listener: %d", w.Code)
	}
}
