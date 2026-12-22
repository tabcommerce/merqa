package bootstrap

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/api/internal/http/identity"
	accountroutes "tabcommerce.io/api/internal/http/routes/account"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

const hostTestOrigin = "https://admin.shop.test"

// hostSSOFixture is a store with an owner whose instance names its Admin origin; trust gives it
// the control plane's key.
type hostSSOFixture struct {
	*storeFixture
	key   ed25519.PrivateKey
	email string
}

func newHostSSOFixture(t *testing.T, secure bool) *hostSSOFixture {
	t.Helper()
	sealing, _ := sealedbox.GenerateKey()
	f := &hostSSOFixture{storeFixture: storeFixtureWithServiceContext(t, &svc.ServiceContext{
		DB: pgtest.PristinePool(t), Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), SealingKey: sealing, StorefrontPublicKey: sealing.Public(),
		Config: svc.Config{Environment: "development", PreviewOrigin: "https://{token}.preview.test", AdminOrigin: hostTestOrigin, SecureCookies: secure},
	})}
	if err := f.db.QueryRow(t.Context(), `SELECT u.email FROM users u JOIN memberships m ON m.user_id=u.id`).Scan(&f.email); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *hostSSOFixture) trust() {
	f.t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	f.key = private
	encoded := base64.StdEncoding.EncodeToString(public)
	if _, _, err := accounts.ProvisionHost(f.t.Context(), f.db, accounts.HostProvision{PublicKey: &encoded}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *hostSSOFixture) ticket(change func(map[string]any)) string {
	f.t.Helper()
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	now := time.Now().Unix()
	claims := map[string]any{"v": 1, "iss": "merqa-host", "aud": hostTestOrigin, "sub": f.email, "store_id": f.store.String(), "iat": now, "exp": now + 60, "jti": base64.RawURLEncoding.EncodeToString(id)}
	if change != nil {
		change(claims)
	}
	raw, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(f.key, []byte(payload)))
}

// post is the Host console's form: a cross-site post from another origin, as a browser sends it.
func (f *hostSSOFixture) post(target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://host.merqa.test")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Dest", "document")
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func (f *hostSSOFixture) enter(ticket string) *httptest.ResponseRecorder {
	return f.post(accountroutes.HostSignInPath, url.Values{"token": {ticket}}.Encode())
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v (status %d %s)", cookies, w.Code, w.Body)
	}
	return cookies[0]
}

func TestHostSignInGivesTheSessionAPasswordSignInGives(t *testing.T) {
	for _, secure := range []bool{false, true} {
		f := newHostSSOFixture(t, secure)
		f.trust()
		w := f.enter(f.ticket(nil))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/admin" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Body.Len() > 64 {
			t.Fatalf("secure %t: %d %v %s", secure, w.Code, w.Header(), w.Body)
		}
		got := sessionCookie(t, w)

		// The cookie a password sign-in sets, attribute for attribute.
		req := httptest.NewRequest(http.MethodPost, "/api/v1/account/sign-in", strings.NewReader(`{"email":"`+f.email+`","password":"test-password-with-length"}`))
		req.Header.Set("Content-Type", "application/json")
		signIn := httptest.NewRecorder()
		f.router.ServeHTTP(signIn, req)
		want := sessionCookie(t, signIn)
		if got.Name != identity.SessionCookieName(secure) || got.Name != want.Name || got.Path != want.Path || got.Domain != want.Domain || got.HttpOnly != want.HttpOnly ||
			got.Secure != want.Secure || got.SameSite != want.SameSite || got.MaxAge != want.MaxAge || got.Expires.Sub(want.Expires).Abs() > time.Minute || len(got.Value) != len(want.Value) || got.Value == want.Value {
			t.Fatalf("secure %t: host cookie %+v, password cookie %+v", secure, got, want)
		}
		// It opens the Admin API as the owner, in the owner's store.
		for _, cookie := range []*http.Cookie{got, want} {
			req = httptest.NewRequest(http.MethodGet, "/api/v1/stores", nil)
			req.AddCookie(cookie)
			stores := httptest.NewRecorder()
			f.router.ServeHTTP(stores, req)
			if stores.Code != http.StatusOK || !strings.Contains(stores.Body.String(), f.store.String()) || !strings.Contains(stores.Body.String(), `"role":"owner"`) {
				t.Fatalf("secure %t: stores %d %s", secure, stores.Code, stores.Body)
			}
		}
	}
}

func TestHostSignInRefusalsAllLookAlike(t *testing.T) {
	f := newHostSSOFixture(t, true)
	f.trust()
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	used := f.ticket(nil)
	if w := f.enter(used); w.Header().Get("Location") != "/admin" {
		t.Fatal(w.Code, w.Header())
	}
	forged := f.ticket(nil)
	payload, _, _ := strings.Cut(forged, ".")
	forged = payload + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(stranger, []byte(payload)))
	valid := f.ticket(nil)
	responses := map[string]*httptest.ResponseRecorder{
		"expired":        f.enter(f.ticket(func(c map[string]any) { c["iat"], c["exp"] = time.Now().Unix()-600, time.Now().Unix()-540 })),
		"wrong audience": f.enter(f.ticket(func(c map[string]any) { c["aud"] = "https://admin.other.test" })),
		"wrong key":      f.enter(forged),
		"replayed":       f.enter(used),
		"unknown email":  f.enter(f.ticket(func(c map[string]any) { c["sub"] = "nobody@example.test" })),
		"no ticket":      f.post(accountroutes.HostSignInPath, ""),
		// A ticket in the address would reach logs and Referer: only the form's counts.
		"ticket in the address": f.post(accountroutes.HostSignInPath+"?token="+url.QueryEscape(valid), ""),
		"json body": func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, accountroutes.HostSignInPath, strings.NewReader(`{"token":"`+valid+`"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, req)
			return w
		}(),
		"oversized form": f.post(accountroutes.HostSignInPath, "token="+strings.Repeat("A", 8192)),
	}
	for name, w := range responses {
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/admin/sign-in?host=failed" || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
		if body := w.Body.String(); body != responses["expired"].Body.String() {
			t.Errorf("%s: body %q differs", name, body)
		}
	}
	// None of those spent the ticket that only travelled in the address or in JSON.
	if w := f.enter(valid); w.Header().Get("Location") != "/admin" {
		t.Fatal(w.Code, w.Header())
	}
	// The route's exemption is its own: any other cross-site write is still refused.
	if w := f.post("/api/v1/account/sign-in", "email=a&password=b"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "cross_origin_request") {
		t.Fatalf("cross-site sign-in: %d %s", w.Code, w.Body)
	}
	// And it never reads a session: one carried along changes nothing.
	req := httptest.NewRequest(http.MethodGet, accountroutes.HostSignInPath, nil)
	req.AddCookie(&http.Cookie{Name: identity.SecureCookieName, Value: f.session.Token})
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", w.Code)
	}
}

func TestHostSignInDoesNotExistWithoutAKey(t *testing.T) {
	f := newHostSSOFixture(t, true)
	// Self-hosted: no key was ever given.
	if w := f.post(accountroutes.HostSignInPath, "token=x.y"); w.Code != http.StatusNotFound || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Location") != "" {
		t.Fatalf("no key: %d %v", w.Code, w.Header())
	}
	// The key is there but the instance does not name its Admin origin.
	f.trust()
	ticket := f.ticket(nil)
	f.sc.Config.AdminOrigin = ""
	f.router = newRouter(f.sc)
	if w := f.enter(ticket); w.Code != http.StatusNotFound {
		t.Fatalf("no origin: %d %v", w.Code, w.Header())
	}
	var rows int
	if err := f.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM host_sso_tickets) + (SELECT count(*) FROM audit_events WHERE action='account.host_sign_in')`).Scan(&rows); err != nil || rows != 0 {
		t.Fatal(rows, err)
	}
}

func TestHostSignInIsLimitedPerClientAddress(t *testing.T) {
	f := newHostSSOFixture(t, true)
	f.trust()
	for range accountroutes.HostSignInsPerClient {
		if w := f.enter("x.y"); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	// Past the limit a good ticket is turned away before it is looked at, so it is not spent.
	ticket := f.ticket(nil)
	if w := f.enter(ticket); w.Header().Get("Location") != "/admin/sign-in?host=failed" || w.Header().Get("Retry-After") == "" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("over the limit: %d %v", w.Code, w.Header())
	}
	var spent int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM host_sso_tickets`).Scan(&spent); err != nil || spent != 0 {
		t.Fatal(spent, err)
	}
	// Another address is not affected.
	req := httptest.NewRequest(http.MethodPost, accountroutes.HostSignInPath, strings.NewReader(url.Values{"token": {ticket}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "198.51.100.7:4000"
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Header().Get("Location") != "/admin" {
		t.Fatalf("other address: %d %v", w.Code, w.Header())
	}
}
