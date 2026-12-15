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
	admin      http.Handler
}

func newSurfaces(t *testing.T, env map[string]string) surfaces {
	t.Helper()
	for _, key := range []string{"MERQA_STOREFRONT_HOSTS", "MERQA_ADMIN_HOSTS", "MERQA_ADMIN_LISTEN_ADDR", "PREVIEW_DOMAIN", "FEEDS_PUBLIC_ORIGIN", "MERQA_UGC_HOST"} {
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
	s.main = routes(context.Background(), ping, byHost(hosts, false, admin, storeHandler(s.store.Server, api.AdminCookieNames()), feeds, http.NotFoundHandler()))
	s.admin = routes(context.Background(), ping, byHost(hosts, true, admin, nil, nil, nil))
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

func TestHostsReachOneSurface(t *testing.T) {
	s := newSurfaces(t, map[string]string{
		"MERQA_STOREFRONT_HOSTS": "shop.test, *.stores.test", "MERQA_ADMIN_HOSTS": "admin.test,admin.stores.test",
		"MERQA_UGC_HOST": "ugc.test", "PREVIEW_DOMAIN": "preview.test", "FEEDS_PUBLIC_ORIGIN": "https://feeds.test",
	})
	s.check(t, s.main, []hostCase{
		// The storefront: pages, its own API and theme previews.
		{"shop.test", "GET", "/", 200, "storefront"},
		{"SHOP.test.:8080", "GET", "/products/tee", 200, "storefront"},
		{"shop.test", "POST", "/api/storefront/v1/cart", 200, "storefront"},
		{"shop.test", "GET", "/wp-json/wc/v3/orders", 404, ""},
		{"admin.test", "GET", "/wp-json/wc/v3/orders", 200, "api"},
		{"demo.stores.test", "GET", "/", 200, "storefront"},
		{"token.preview.test", "GET", "/", 200, "storefront"},
		// A storefront host mounts nothing of the Admin.
		{"shop.test", "GET", "/admin", 404, ""},
		{"shop.test", "GET", "/admin/orders", 404, ""},
		{"shop.test", "GET", "/api", 404, ""},
		{"shop.test", "GET", "/api/v1/health", 404, ""},
		{"shop.test", "POST", "/api/v1/account/sign-in", 404, ""},
		// The Merqa Host sign-in is the Admin's: a storefront host has no such address.
		{"shop.test", "POST", "/auth/host", 404, ""},
		{"demo.stores.test", "POST", "/auth/host", 404, ""},
		{"admin.test", "POST", "/auth/host", 200, "api"},
		{"admin.test", "GET", "/auth/hostile", 200, "shell"},
		{"shop.test", "GET", "/api/v1/customers", 404, ""},
		{"shop.test", "POST", "/api/v1/orders/1/refunds", 404, ""},
		{"shop.test", "GET", "/api/public/v1/products", 404, ""},
		{"shop.test", "POST", "/api/apps/v1/oauth/token", 404, ""},
		{"shop.test", "GET", "/api/ops/apps", 404, ""},
		{"shop.test", "POST", "/api/internal/customer-code", 404, ""},
		{"shop.test", "POST", "/api/hooks/resend", 404, ""},
		{"admin.test", "POST", "/api/hooks/resend", 200, "api"},
		{"demo.stores.test", "GET", "/api/v1/health", 404, ""},
		{"token.preview.test", "GET", "/api/v1/health", 404, ""},
		// The Admin host: the console and the API, never a storefront page.
		{"admin.test", "GET", "/", 200, "shell"},
		{"admin.test", "GET", "/store/1/orders", 200, "shell"},
		{"admin.test", "GET", "/products/tee", 200, "shell"},
		{"admin.test", "GET", "/cart", 200, "shell"},
		// Uploads on the local volume: services/api shows them to signed-in members.
		{"admin.test", "GET", "/media/hash/file.jpg", 200, "api"},
		{"admin.test", "GET", "/f/token/google.xml", 404, ""},
		{"admin.test", "POST", "/cart", 405, ""},
		{"admin.test", "GET", "/assets/x.js", 200, "asset"},
		{"admin.test:8443", "GET", "/api/v1/health", 200, "api"},
		{"admin.test", "POST", "/api/v1/account/sign-in", 200, "api"},
		{"admin.test", "POST", "/api/storefront/v1/cart", 200, "api"}, // services/api has no such route: its 404
		// An exact Admin host wins over a storefront wildcard.
		{"admin.stores.test", "GET", "/api/v1/health", 200, "api"},
		{"feeds.test", "GET", "/f/token/google.xml", 200, "api"},
		{"ugc.test", "GET", "/api/v1/health", 404, ""},
		{"evil.test", "GET", "/reviews/123/1", 421, ""},
		// Every other host is refused.
		{"evil.test", "GET", "/", 421, ""},
		{"evil.test", "GET", "/api/v1/health", 421, ""},
		{"", "GET", "/", 421, ""},
		{"10.0.0.7", "GET", "/api/v1/health", 421, ""},
		{"admin.test.evil.test", "GET", "/api/v1/health", 421, ""},
		{"notadmin.test", "GET", "/", 421, ""},
		{"stores.test", "GET", "/", 421, ""},
		{"a.b.stores.test", "GET", "/", 421, ""},
		{"preview.test", "GET", "/", 421, ""},
		// Probes answer whatever the host.
		{"evil.test", "GET", "/healthz", 204, ""},
		{"10.0.0.7", "GET", "/readyz", 200, ""},
	})
}

// An instance with one hostname gives the Admin its own port: each listener serves one surface.
func TestAdminListenerServesTheAdminAlone(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "shop.test", "MERQA_ADMIN_LISTEN_ADDR": "127.0.0.1:0"})
	s.check(t, s.main, []hostCase{
		{"shop.test", "GET", "/", 200, "storefront"},
		{"shop.test", "GET", "/admin/orders", 404, ""},
		{"shop.test", "GET", "/api/v1/health", 404, ""},
		{"shop.test", "POST", "/api/v1/account/sign-in", 404, ""},
		{"other.test", "GET", "/", 421, ""},
	})
	s.check(t, s.admin, []hostCase{
		{"shop.test:8443", "GET", "/store/1/orders", 200, "shell"},
		{"shop.test:8443", "GET", "/api/v1/health", 200, "api"},
		{"shop.test:8443", "POST", "/api/storefront/v1/cart", 200, "api"},
		{"other.test:8443", "GET", "/api/v1/health", 421, ""},
		{"other.test", "GET", "/healthz", 204, ""},
	})
}

// A browser sends a host's cookies to every port of it, and a sibling host can set cookies for the
// parent domain: the storefront never sees the Admin's, whatever arrives.
func TestStorefrontNeverSeesAdminCookies(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "admin.test"})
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
	r.Host = "admin.test"
	r.Header.Set("Cookie", "__Host-merqa_session=s")
	s.main.ServeHTTP(httptest.NewRecorder(), r)
	if got := strings.Join(s.api.cookies, "|"); got != "__Host-merqa_session=s" {
		t.Errorf("api saw %q", got)
	}
}

func TestHostPolicyConfiguration(t *testing.T) {
	t.Setenv("MERQA_UGC_HOST", "")
	for _, tc := range []struct {
		name, environment, stores, admins, listen, feeds string
		ok                                               bool
	}{
		{"development defaults", "development", "", "", "", "", true},
		{"production needs both lists", "production", "", "", "", "", false},
		{"production needs the admin list", "production", "shop.test", "", "", "", false},
		{"production needs the storefront list", "test", "", "admin.test", "", "", false},
		{"separate hosts", "production", "shop.test,www.shop.test", "admin.shop.test", "", "", true},
		{"one host cannot be both", "production", "shop.test", "SHOP.test", "", "", false},
		{"one host with the admin on its own port", "production", "shop.test", "shop.test", ":8443", "", true},
		{"the feeds host is public", "production", "shop.test", "feeds.shop.test", "", "https://feeds.shop.test", false},
		{"no admin wildcard", "production", "shop.test", "*.admin.test", "", "", false},
		{"no origin", "production", "https://shop.test", "admin.test", "", "", false},
		{"no port", "production", "shop.test", "admin.test:8443", "", "", false},
		{"no path", "production", "shop.test/store", "admin.test", "", "", false},
		{"no inner wildcard", "production", "shop.*.test", "admin.test", "", "", false},
		{"ipv6 literal", "production", "[::1]", "admin.test", "", "", true},
	} {
		for key, value := range map[string]string{"MERQA_STOREFRONT_HOSTS": tc.stores, "MERQA_ADMIN_HOSTS": tc.admins, "MERQA_ADMIN_LISTEN_ADDR": tc.listen, "FEEDS_PUBLIC_ORIGIN": tc.feeds, "PREVIEW_DOMAIN": ""} {
			t.Setenv(key, value)
		}
		if _, err := hostPolicyFromEnv(tc.environment); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// Development: stores on localhost and <store>.localhost, the Admin on admin.localhost.
	for _, key := range []string{"MERQA_STOREFRONT_HOSTS", "MERQA_ADMIN_HOSTS", "MERQA_ADMIN_LISTEN_ADDR", "FEEDS_PUBLIC_ORIGIN"} {
		t.Setenv(key, "")
	}
	t.Setenv("PREVIEW_DOMAIN", "preview.localhost")
	hosts, err := hostPolicyFromEnv("development")
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]surface{
		"localhost:8080": storeSurface, "127.0.0.1:8080": storeSurface, "demo.localhost:8080": storeSurface, "token.preview.localhost:8080": storeSurface,
		"admin.localhost:8080": adminSurface, "example.com": noSurface, "[::1]:8080": noSurface,
	} {
		if got := hosts.surface(host, false); got != want {
			t.Errorf("%s: surface %d, want %d", host, got, want)
		}
	}
}

func TestUGCHostMustBeDedicated(t *testing.T) {
	t.Setenv("MERQA_STOREFRONT_HOSTS", "shop.test,*.stores.test")
	t.Setenv("MERQA_ADMIN_HOSTS", "admin.test")
	t.Setenv("MERQA_ADMIN_LISTEN_ADDR", ":8443")
	t.Setenv("PREVIEW_DOMAIN", "preview.test")
	t.Setenv("FEEDS_PUBLIC_ORIGIN", "https://feeds.test")
	for _, host := range []string{"shop.test", "x.stores.test", "admin.test", "token.preview.test", "feeds.test", "*.test", "https://ugc.test", "ugc.test:443", "ugc.test,other.test", "127.1"} {
		t.Setenv("MERQA_UGC_HOST", host)
		if _, err := hostPolicyFromEnv("production"); err == nil {
			t.Errorf("accepted %q", host)
		}
	}
	t.Setenv("MERQA_UGC_HOST", "UGC.test.")
	policy, err := hostPolicyFromEnv("production")
	if err != nil || policy.ugc != "ugc.test" || policy.surface("ugc.test:443", false) != ugcSurface || policy.surface("ugc.test", true) != noSurface {
		t.Fatalf("UGC host routing: %+v %v", policy, err)
	}
}

func TestBridgeRoutesAreGone(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "admin.test"})
	for _, host := range []string{"shop.test", "admin.test"} {
		s.check(t, s.main, []hostCase{
			{host, "GET", "/api/bridge", 404, ""},
			{host, "POST", "/api/bridge/events", 404, ""},
			{host, "GET", "/api/bridge/other", 404, ""},
		})
	}
}

func TestDefaultStorefrontFeedPath(t *testing.T) {
	t.Setenv("SHOP_HOST", "shop.test")
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "admin.test"})
	s.check(t, s.main, []hostCase{{"shop.test", "GET", "/f/token/example.xml", 200, "api"}, {"shop.test", "GET", "/api/v1/feeds", 404, ""}, {"admin.test", "GET", "/f/token/example.xml", 404, ""}})
}

func TestForwardedHostIsNotRead(t *testing.T) {
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "admin.test"})
	for path, want := range map[string]int{"/": 200, "/admin": 404, "/api/v1/account": 404} {
		r := httptest.NewRequest("GET", "https://shop.test"+path, nil)
		r.Header.Set("X-Forwarded-Host", "admin.test")
		w := httptest.NewRecorder()
		s.main.ServeHTTP(w, r)
		if w.Code != want || (path == "/" && w.Body.String() != "storefront") || s.api.hits != 0 {
			t.Errorf("%s: status %d, body %q, api hits %d", path, w.Code, w.Body.String(), s.api.hits)
		}
	}
}

func TestFallbackLegacyCookieWrites(t *testing.T) {
	const admin = "https://shop.test:8443"
	const store = "https://shop.test"
	t.Setenv("ADMIN_ORIGIN", admin)
	s := newSurfaces(t, map[string]string{"MERQA_STOREFRONT_HOSTS": "shop.test", "MERQA_ADMIN_HOSTS": "shop.test", "MERQA_ADMIN_LISTEN_ADDR": ":8443"})
	for _, tc := range []struct {
		name, origin, referer string
		want                  int
	}{
		{"store origin", store, "", 403},
		{"store referer", "", store + "/cart", 403},
		{"no origin information", "", "", 403},
		{"admin origin", admin, "", 200},
		{"admin referer", "", admin + "/orders", 200},
		{"wrong scheme", "http://shop.test:8443", "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", admin+"/api/v1/account/sign-out", nil)
			r.Header.Set("Cookie", "__Host-merqa_session=session; cart=1")
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.referer != "" {
				r.Header.Set("Referer", tc.referer)
			}
			w := httptest.NewRecorder()
			s.admin.ServeHTTP(w, r)
			if w.Code != tc.want || tc.want == 403 && !strings.Contains(w.Body.String(), `"code":"cross_origin_request"`) {
				t.Errorf("admin write: %d %q", w.Code, w.Body.String())
			}
			r = r.Clone(r.Context())
			r.Method, r.Host, r.URL.Path = "GET", "shop.test", "/"
			w = httptest.NewRecorder()
			s.main.ServeHTTP(w, r)
			if w.Code != 200 || strings.Join(s.store.cookies, "|") != "cart=1" || w.Header().Get("Set-Cookie") != "" {
				t.Errorf("storefront: %d cookies %q response headers %v", w.Code, s.store.cookies, w.Header())
			}
		})
	}
}

func TestFixedPreviewHostReserved(t *testing.T) {
	t.Setenv("MERQA_STOREFRONT_HOSTS", "shop.test")
	t.Setenv("MERQA_ADMIN_HOSTS", "admin.shop.test")
	t.Setenv("PREVIEW_ORIGIN", "https://preview.shop.test")
	p, err := hostPolicyFromEnv("production")
	if err != nil || !p.allowed(context.Background(), "preview.shop.test") || p.surface("preview.shop.test", false) == noSurface {
		t.Fatalf("preview not served: %v", err)
	}
	for _, bad := range []string{"https://shop.test", "https://admin.shop.test", "https://shop.test:9443"} {
		t.Setenv("PREVIEW_ORIGIN", bad)
		if _, err := hostPolicyFromEnv("production"); err == nil {
			t.Errorf("accepted collision %s", bad)
		}
	}
}

func TestDedicatedPreviewListenerIsolation(t *testing.T) {
	t.Setenv("PREVIEW_ORIGIN", "https://shop.test:9443")
	t.Setenv("MERQA_PREVIEW_LISTEN_ADDR", "127.0.0.1:9080")
	t.Setenv("MERQA_STOREFRONT_HOSTS", "shop.test")
	t.Setenv("MERQA_ADMIN_HOSTS", "shop.test")
	t.Setenv("ADMIN_ORIGIN", "https://shop.test:8443")
	t.Setenv("MERQA_ADMIN_LISTEN_ADDR", ":8443")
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
		{"shop.test:9443", "/__preview/abc/cart/?x=1", 200},
		{"shop.test:9443", "/__preview/abc/admin", 404},
		{"shop.test:9443", "/__preview/abc/api/v1/themes", 404},
		{"shop.test:9443", "/__preview/abc/api/public/v1/foo", 404},
		{"shop.test:9443", "/__preview/abc/%2e%2e/cart/", 404},
		{"shop.test:9443", "/__preview/abc/%2fadmin", 404},
		{"shop.test", "/__preview/abc/cart/", 421},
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
	byHost(p, false, nil, store, nil, nil).ServeHTTP(w, r)
	if w.Code != 404 {
		t.Errorf("spoofed listener: %d", w.Code)
	}
}
