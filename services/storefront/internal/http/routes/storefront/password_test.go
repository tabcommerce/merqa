package storefront

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/seo"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/storeapi"
)

// The storefront password (storefront-password.md): with it on, every shopper route answers the
// password page, never cached, until the visitor enters the password; changing or turning it off
// revokes earlier admissions; preview hosts are not gated.
func TestStorefrontPasswordGate(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE stores SET edge_paused=false, password_enabled=true, password='let me in', password_message='Opening Monday' WHERE singleton`)
	exec(`INSERT INTO domains(host,kind,is_primary) VALUES('gate.platform.test','platform',true)`)
	h := NewHandler(Deps{Secure: true, PreviewDomain: "preview.test", Sites: sites.New(sites.Deps{DB: db})})
	gate := h.PasswordGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("STORE CONTENT")) }))
	send := func(method, host, target string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		var r *http.Request
		if form != nil {
			r = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "https://"+host)
		} else {
			r = httptest.NewRequest(method, target, nil)
		}
		r.Host = host
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		return w
	}
	blocked := func(w *httptest.ResponseRecorder, what string) {
		t.Helper()
		if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "STORE CONTENT") || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: %d %q %q", what, w.Code, w.Header().Get("Cache-Control"), w.Body.String())
		}
	}
	passed := func(w *httptest.ResponseRecorder, what string) {
		t.Helper()
		if w.Code != http.StatusOK || w.Body.String() != "STORE CONTENT" {
			t.Fatalf("%s: %d %q", what, w.Code, w.Body.String())
		}
	}

	page := send("GET", "gate.platform.test", "/", nil, nil)
	blocked(page, "home")
	if body := page.Body.String(); !strings.Contains(body, `action="/password"`) || !strings.Contains(body, "Opening Monday") || page.Header().Get("X-Robots-Tag") == "" {
		t.Fatalf("password page: %q %v", body, page.Header())
	}
	for _, target := range []string{"/products/hat", "/cart", "/account", "/checkout", "/fr/checkout?checkout_policy=version", "/__merqa/section?sections=header", "/sitemap.xml", "/assets/abc/theme.css"} {
		blocked(send("GET", "gate.platform.test", target, nil, nil), target)
	}
	if api := send("POST", "gate.platform.test", "/api/storefront/v1/cart/add", nil, nil); api.Code != http.StatusUnauthorized || !strings.Contains(api.Body.String(), "password_required") {
		t.Fatalf("storefront API: %d %q", api.Code, api.Body.String())
	}
	for _, path := range []string{"/api/storefront/v1/forms/withdrawal/review", "/api/storefront/v1/forms/withdrawal/confirm", "/__merqa/challenge/form"} {
		passed(send("POST", "gate.platform.test", path, nil, nil), path)
	}
	blocked(send("POST", "gate.platform.test", "/api/storefront/v1/forms/withdrawal/contact", nil, nil), "unknown write")
	// Theme assets pass only where they are served (TestPasswordGateOpensAssetsOnlyWhenServed).
	for _, target := range []string{"/__merqa/checkout.js", "/healthz", "/.well-known/merqa-domain"} {
		passed(send("GET", "gate.platform.test", target, nil, nil), target)
	}
	for _, path := range []string{"/", "/media/hash/name"} {
		if w := send("GET", "tok.preview.test", path, nil, nil); w.Code != 410 {
			t.Fatalf("unverified preview reached %s: %d", path, w.Code)
		}
	}

	wrong := send("POST", "gate.platform.test", "/password", url.Values{"password": {"guess"}}, nil)
	blocked(wrong, "wrong password")
	if wrong.Header().Get("Set-Cookie") != "" || !strings.Contains(wrong.Body.String(), "password isn’t right") {
		t.Fatalf("wrong password: %v %q", wrong.Header(), wrong.Body.String())
	}
	foreign := httptest.NewRequest("POST", "/password", strings.NewReader("password=let+me+in"))
	foreign.Host, foreign.Header["Content-Type"] = "gate.platform.test", []string{"application/x-www-form-urlencoded"}
	foreign.Header.Set("Origin", "https://evil.test")
	fw := httptest.NewRecorder()
	gate.ServeHTTP(fw, foreign)
	if fw.Code != http.StatusForbidden {
		t.Fatalf("cross-site password post: %d", fw.Code)
	}

	right := send("POST", "gate.platform.test", "/password", url.Values{"password": {"let me in"}, "return_to": {"/products/hat?variant=2"}}, nil)
	if right.Code != http.StatusSeeOther || right.Header().Get("Location") != "/products/hat?variant=2" {
		t.Fatalf("right password: %d %q", right.Code, right.Header().Get("Location"))
	}
	cookies := right.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != accessCookie || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("access cookie: %+v", cookies)
	}
	access := cookies[0]
	passed(send("GET", "gate.platform.test", "/products/hat", nil, access), "admitted visitor")
	if outside := send("POST", "gate.platform.test", "/password", url.Values{"password": {"let me in"}, "return_to": {"https://evil.test/"}}, nil); outside.Header().Get("Location") != "/" {
		t.Fatalf("return_to left the store: %q", outside.Header().Get("Location"))
	}
	// A shop link opened again: the empty fragment replaces the one carrying the password.
	if again := send("GET", "gate.platform.test", "/password", nil, access); again.Code != http.StatusSeeOther || again.Header().Get("Location") != "/#" {
		t.Fatalf("admitted visitor on the password page: %d %q", again.Code, again.Header().Get("Location"))
	}
	forged := &http.Cookie{Name: accessCookie, Value: strings.Repeat("A", len(access.Value))}
	blocked(send("GET", "gate.platform.test", "/", nil, forged), "forged cookie")

	// A changed password (a new token) ends every admission.
	exec(`UPDATE stores SET password_token=uuid_send(gen_random_uuid())||uuid_send(gen_random_uuid()) WHERE singleton`)
	blocked(send("GET", "gate.platform.test", "/", nil, access), "revoked cookie")

	// Off: the store is open and /password goes home.
	exec(`UPDATE stores SET password_enabled=false WHERE singleton`)
	passed(send("GET", "gate.platform.test", "/products/hat", nil, nil), "open store")
	if home := send("GET", "gate.platform.test", "/password", nil, nil); home.Code != http.StatusSeeOther || home.Header().Get("Location") != "/#" {
		t.Fatalf("password page on an open store: %d %q", home.Code, home.Header().Get("Location"))
	}
}

// Local development runs over plain HTTP, where browsers refuse __Host- cookies: the access cookie
// drops the prefix and Secure there, like the cart cookie, and is the one the gate then reads.
func TestStorefrontPasswordCookieOnPlainHTTP(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `UPDATE stores SET password_enabled=true, password='open' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,is_primary) VALUES('local.platform.test','platform',true)`); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Secure: false, PreviewDomain: "preview.test", Sites: sites.New(sites.Deps{DB: db})})
	gate := h.PasswordGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("STORE CONTENT")) }))
	r := httptest.NewRequest("POST", "/password", strings.NewReader("password=open"))
	r.Host = "local.platform.test"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://local.platform.test")
	w := httptest.NewRecorder()
	gate.ServeHTTP(w, r)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusSeeOther || len(cookies) != 1 || cookies[0].Name != "merqa_storefront_access" || cookies[0].Secure {
		t.Fatalf("plain HTTP admission: %d %+v", w.Code, cookies)
	}
	next := httptest.NewRequest("GET", "/", nil)
	next.Host = "local.platform.test"
	next.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	gate.ServeHTTP(w, next)
	if w.Body.String() != "STORE CONTENT" {
		t.Fatalf("admitted visitor on plain HTTP: %d %q", w.Code, w.Body.String())
	}
}

// Theme assets pass the password only where this process serves them (/assets/{sha}/{name} with
// an asset store). Elsewhere such a path would reach the page renderer, which shows the store's
// navigation and 404 template.
func TestPasswordGateOpensAssetsOnlyWhenServed(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `UPDATE stores SET password_enabled=true, password='open' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,is_primary) VALUES('assets.platform.test','platform',true)`); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 64)
	for _, tc := range []struct {
		assets *assetstore.Dir
		path   string
		open   bool
	}{
		{nil, "/assets/" + sha + "/theme.css", false},
		{nil, "/assets/abc/theme.css", false},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets/" + sha + "/theme.css", true},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets/abc/theme.css", true},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets/", false},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets/theme.css", false},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets/" + sha + "/", false},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets//theme.css", false},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets/" + sha + "/x/theme.css", false},
		{&assetstore.Dir{Root: t.TempDir()}, "/assets/" + sha + "/theme.css/", false},
	} {
		h := NewHandler(Deps{Secure: true, Assets: tc.assets, Sites: sites.New(sites.Deps{DB: db})})
		gate := h.PasswordGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("STORE CONTENT")) }))
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Host = "assets.platform.test"
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		opened := w.Code == http.StatusOK && w.Body.String() == "STORE CONTENT"
		if opened != tc.open || !opened && w.Code != http.StatusUnauthorized {
			t.Errorf("assets served=%v %s: %d %q, want open=%v", tc.assets != nil, tc.path, w.Code, w.Body.String(), tc.open)
		}
	}
}

func TestProtectedPlatformStorefrontSEO(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	const host = "protected.platform.test"
	if _, err := db.Exec(ctx, `UPDATE stores SET password_enabled=true WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,is_primary) VALUES($1,'platform',true)`, host); err != nil {
		t.Fatal(err)
	}
	sitesService := sites.New(sites.Deps{DB: db, IncludeServicePauses: true})
	asked := false
	h := NewHandler(Deps{Sites: sitesService, Logger: slog.Default(), SEO: seo.New(seo.Deps{
		CatalogSitemap: func(context.Context, uuid.UUID, markets.Selection, string, int) (*storeapi.SitemapSummary, []storeapi.SitemapEntry, error) {
			asked = true
			return &storeapi.SitemapSummary{}, nil, nil
		},
	})})
	r := chi.NewRouter()
	r.Use(h.PasswordGate)
	r.Get("/access-check", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h.Register(r)
	site, err := sitesService.Host(ctx, host)
	if err != nil {
		t.Fatal(err)
	}
	access := &http.Cookie{Name: h.accessCookieName(), Value: accessValue(site)}
	get := func(path string, admitted bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		if admitted {
			req.AddCookie(access)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct {
		path     string
		admitted bool
		status   int
	}{
		{"/access-check", false, http.StatusUnauthorized},
		{"/access-check", true, http.StatusOK},
		{"/robots.txt", false, http.StatusOK},
		{"/sitemap.xml", true, http.StatusNotFound},
		{"/sitemap_products_1.xml", true, http.StatusNotFound},
		{"/fr/sitemap_products_1.xml", true, http.StatusNotFound},
	} {
		response := get(tc.path, tc.admitted)
		if response.Code != tc.status || response.Header().Get("X-Robots-Tag") != "noindex" || strings.Contains(response.Body.String(), "Sitemap:") {
			t.Errorf("%s admitted=%v: status=%d robots=%q", tc.path, tc.admitted, response.Code, response.Header().Get("X-Robots-Tag"))
		}
	}
	if asked {
		t.Fatal("protected SEO requests read the store's catalog")
	}
}

// SF2-02: a host that redirects to the primary domain answers nothing itself, so its API routes
// cannot be used to read a protected store without the password.
func TestPasswordGateRedirectsAPIOnRedirectingHost(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `UPDATE stores SET edge_paused=false, password_enabled=true, password='let me in' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,is_primary) VALUES('gate.platform.test','platform',true),('alias.shop.test','custom',false)`); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Secure: true, PreviewDomain: "preview.test", Sites: sites.New(sites.Deps{DB: db})})
	gate := h.PasswordGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("STORE CONTENT")) }))
	for _, tc := range []struct {
		method, target string
		status         int
	}{
		{"GET", "/api/storefront/v1/cart", http.StatusMovedPermanently},
		{"POST", "/api/storefront/v1/products/query", http.StatusPermanentRedirect},
		{"POST", "/api/storefront/v1/cart/add", http.StatusPermanentRedirect},
		{"GET", "/products/hat", http.StatusMovedPermanently},
	} {
		r := httptest.NewRequest(tc.method, tc.target, strings.NewReader(`{}`))
		r.Host = "alias.shop.test"
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Location") != "https://gate.platform.test"+tc.target || strings.Contains(w.Body.String(), "STORE CONTENT") {
			t.Fatalf("%s %s: %d %q %q", tc.method, tc.target, w.Code, w.Header().Get("Location"), w.Body.String())
		}
	}
	r := httptest.NewRequest("GET", "/.well-known/merqa-domain", nil)
	r.Host = "alias.shop.test"
	w := httptest.NewRecorder()
	gate.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Body.String() != "STORE CONTENT" {
		t.Fatalf("domain check on the redirecting host: %d", w.Code)
	}
}

// storefront-password.md: a protected store still lets a recipient unsubscribe. The one-click route
// passes on every host, even one that redirects to the primary domain (RFC 8058 forbids redirecting
// the POST); the existing pages and their two token calls pass on the store's own host; everything
// else still asks for the password.
func TestPasswordGateLeavesUnsubscribeOpen(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := context.Background()
	pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `UPDATE stores SET edge_paused=false, password_enabled=true, password='let me in' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,is_primary) VALUES('gate.platform.test','platform',true),('alias.shop.test','custom',false)`); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Secure: true, PreviewDomain: "preview.test", Sites: sites.New(sites.Deps{DB: db})})
	var seen string
	gate := h.PasswordGate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = string(body)
		_, _ = w.Write([]byte("STORE CONTENT"))
	}))
	sendBody := func(method, host, target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Host = host
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		return w
	}
	send := func(method, host, target string) *httptest.ResponseRecorder {
		return sendBody(method, host, target, "List-Unsubscribe=One-Click")
	}
	review := "/__merqa/unsubscribe/reviews/AbCdEfGhIjKlMnOpQrStUv_-0123456789"
	newsletter := "/__merqa/unsubscribe/newsletter/" + strings.Repeat("ab", 32) + "." + strings.Repeat("T", 22)
	for _, tc := range []struct{ method, host, target string }{
		{"POST", "gate.platform.test", review},
		{"GET", "gate.platform.test", review},
		{"POST", "alias.shop.test", review},
		{"GET", "gate.platform.test", "/reviews/"},
		{"GET", "gate.platform.test", "/subscriptions/"},
		{"POST", "gate.platform.test", "/api/storefront/v1/reviews/unsubscribe"},
		{"GET", "gate.platform.test", "/healthz/oneclick"},
	} {
		if w := send(tc.method, tc.host, tc.target); w.Code != http.StatusOK || w.Body.String() != "STORE CONTENT" {
			t.Fatalf("%s %s%s: %d %q", tc.method, tc.host, tc.target, w.Code, w.Header().Get("Location"))
		}
	}
	for _, tc := range []struct{ method, target string }{
		{"POST", "/api/storefront/v1/reviews/context"},
		{"POST", "/api/storefront/v1/reviews/submit"},
		{"POST", "/api/storefront/v1/forms/subscribe"},
		{"POST", "/reviews/"},
		{"GET", "/reviews/extra"},
		{"GET", "/__merqa/unsubscribe-other"},
		{"GET", "/__merqa/unsubscribe/reviews/x/y"},
		{"POST", "/__merqa/unsubscribe/reviews/x/y"},
		{"GET", "/__merqa/unsubscribe/orders/x"},
		{"GET", "/__merqa/unsubscribe/reviews/"},
		{"GET", "/__merqa/unsubscribe/"},
		{"POST", "/__merqa/unsubscribe/newsletter/" + strings.Repeat("ab", 32)},
		{"POST", newsletter},
		{"GET", "/__merqa/unsubscribe/Reviews/AbCdEfGhIjKlMnOpQrStUv_-0123456789"},
		{"POST", "/__merqa/unsubscribe/newsletter/" + strings.Repeat("ab", 32) + "." + strings.Repeat("T", 22) + "/x"},
	} {
		if w := send(tc.method, "gate.platform.test", tc.target); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "STORE CONTENT") {
			t.Fatalf("%s %s: %d", tc.method, tc.target, w.Code)
		}
	}
	// The existing newsletter page's link needs this on a protected store: the subscription call passes only for
	// unsubscribing, its body intact; confirming stays behind the password.
	unsubscribe := `{"action":"unsubscribe","token":"` + strings.Repeat("ab", 32) + `"}`
	if w := sendBody("POST", "gate.platform.test", "/api/storefront/v1/forms/subscription", unsubscribe); w.Code != http.StatusOK || seen != unsubscribe {
		t.Fatalf("subscription unsubscribe: %d, body %q", w.Code, seen)
	}
	for _, body := range []string{`{"action":"confirm","token":"` + strings.Repeat("ab", 32) + `"}`, `not json`, ``} {
		if w := sendBody("POST", "gate.platform.test", "/api/storefront/v1/forms/subscription", body); w.Code != http.StatusUnauthorized {
			t.Fatalf("subscription %q: %d", body, w.Code)
		}
	}
}

func TestPasswordChangeRevokesAccessCookies(t *testing.T) {
	store := sites.Site{StoreID: uuid.New(), Password: sites.Password{Enabled: true, Token: []byte("original test revision")}}
	h := NewHandler(Deps{Secure: true})
	r := httptest.NewRequest("GET", "/products/shirt", nil)
	r.AddCookie(&http.Cookie{Name: h.accessCookieName(), Value: accessValue(store)})
	if !h.admitted(r, store) {
		t.Fatal("valid admission rejected")
	}
	store.Password.Token = []byte("replacement test revision")
	if h.admitted(r, store) {
		t.Fatal("old admission remained valid after password token rotation")
	}
}

func TestSelfHostedRobotsTracksPasswordProtection(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := context.Background()
	const host = "shop.test"
	if _, err := db.Exec(ctx, `INSERT INTO domains(host,kind,is_primary) VALUES($1,'custom',true)`, host); err != nil {
		t.Fatal(err)
	}
	for _, locked := range []bool{true, false} {
		if _, err := db.Exec(ctx, `UPDATE stores SET password_enabled=$1 WHERE singleton`, locked); err != nil {
			t.Fatal(err)
		}
		h := NewHandler(Deps{Sites: sites.New(sites.Deps{DB: db}), SEO: seo.New(seo.Deps{}), Logger: slog.Default()})
		r := chi.NewRouter()
		r.Use(h.PasswordGate)
		h.Register(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+host+"/robots.txt", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("robots.txt status %d", w.Code)
		}
		if locked {
			if w.Body.String() != "User-agent: *\nDisallow: /\n" || w.Header().Get("X-Robots-Tag") != "noindex" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Errorf("protected robots.txt: %v %s", w.Header(), w.Body)
			}
		} else if !strings.Contains(w.Body.String(), "Sitemap: http://"+host+"/sitemap.xml") || w.Header().Get("X-Robots-Tag") != "" {
			t.Errorf("open robots.txt: %v %s", w.Header(), w.Body)
		}
	}
}
