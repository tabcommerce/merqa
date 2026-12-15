package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/accounts"
	platformhttp "tabcommerce.io/platform/http"
)

func TestStoreComesOnlyFromMembership(t *testing.T) {
	user, member, other := uuid.New(), uuid.New(), uuid.New()
	resolve := func(_ context.Context, token string, storeID uuid.UUID) (accounts.Access, error) {
		if token == "outsider" {
			return accounts.Access{UserID: user}, nil
		}
		if storeID != uuid.Nil {
			t.Fatalf("resolver received request store %v", storeID)
		}
		if token == "good" {
			return accounts.Access{UserID: user, StoreID: member, Role: "owner"}, nil
		}
		return accounts.Access{}, accounts.ErrNoSession
	}

	var status int
	var got uuid.UUID
	handler := Middleware(resolve, false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, status = uuid.Nil, http.StatusOK
		id, err := Store(r.Context())
		var e *platformhttp.HumaErrorEnvelope
		if errors.As(err, &e) {
			status = e.GetStatus()
		}
		got = id
	}))

	for name, tc := range map[string]struct {
		cookie, store string
		status        int
		want          uuid.UUID
	}{
		"no session":      {"", member.String(), http.StatusUnauthorized, uuid.Nil},
		"forged session":  {"forged", member.String(), http.StatusUnauthorized, uuid.Nil},
		"no store header": {"good", "", http.StatusOK, member},
		"not a member":    {"outsider", other.String(), http.StatusForbidden, uuid.Nil},
		"malformed store": {"good", "not-a-uuid", http.StatusOK, member},
		"member":          {"good", member.String(), http.StatusOK, member},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/themes", nil)
		if tc.cookie != "" {
			req.AddCookie(&http.Cookie{Name: CookieName, Value: tc.cookie})
		}
		if tc.store != "" {
			req.Header.Set(StoreHeader, tc.store)
		}
		handler.ServeHTTP(httptest.NewRecorder(), req)
		if status != tc.status || got != tc.want {
			t.Errorf("%s: status %d store %s, want %d %s", name, status, got, tc.status, tc.want)
		}
	}
}

// In secure mode the session cookie is __Host-: host-only, Path=/ and Secure, so a sibling subdomain
// (a store on the platform domain) cannot set one that stands in for it. Development keeps merqa_session.
func TestSecureSessionCookieUsesHostPrefix(t *testing.T) {
	expires := time.Now().Add(time.Hour)
	for _, tc := range []struct {
		secure bool
		name   string
	}{{true, "__Host-merqa_session"}, {false, "merqa_session"}} {
		for _, token := range []string{"token", ""} {
			c := SessionCookie(token, expires, tc.secure)
			if c.Name != tc.name || c.Path != "/" || c.Domain != "" || c.Secure != tc.secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Value != token || (token == "") != (c.MaxAge < 0) {
				t.Errorf("secure=%v token=%q: %+v", tc.secure, token, c)
			}
		}
	}

	// What sign-in sets is what the middleware reads back.
	resolve := func(_ context.Context, token string, _ uuid.UUID) (accounts.Access, error) {
		if token != "good" {
			return accounts.Access{}, accounts.ErrNoSession
		}
		return accounts.Access{UserID: uuid.New()}, nil
	}
	set := SessionCookie("good", expires, true)
	recorder := httptest.NewRecorder()
	http.SetCookie(recorder, &set)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/account", nil)
	for _, c := range recorder.Result().Cookies() {
		req.AddCookie(c)
	}
	if !signedIn(Middleware(resolve, true), req) {
		t.Fatal("the secure session cookie does not sign in")
	}
}

// In secure mode only __Host-merqa_session authenticates: a plain merqa_session (which theme code on a sibling
// subdomain could set for the whole domain) is ignored, even when it carries a valid token.
func TestSecureMiddlewareIgnoresUnprefixedCookie(t *testing.T) {
	resolve := func(_ context.Context, token string, _ uuid.UUID) (accounts.Access, error) {
		if token != "good" {
			return accounts.Access{}, accounts.ErrNoSession
		}
		return accounts.Access{UserID: uuid.New()}, nil
	}
	for _, tc := range []struct {
		secure   bool
		cookies  []string
		signedIn bool
	}{
		{true, []string{"merqa_session"}, false},
		{true, []string{"__Host-merqa_session"}, true},
		{true, []string{"merqa_session", "__Host-merqa_session"}, true},
		{false, []string{"__Host-merqa_session"}, false},
		{false, []string{"merqa_session"}, true},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/account", nil)
		for _, name := range tc.cookies {
			req.AddCookie(&http.Cookie{Name: name, Value: "good"})
		}
		if got := signedIn(Middleware(resolve, tc.secure), req); got != tc.signedIn {
			t.Errorf("secure=%v cookies %v: signed in %v, want %v", tc.secure, tc.cookies, got, tc.signedIn)
		}
	}
	// The secure cookie never falls back to a plain one that comes first with another token.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/account", nil)
	req.AddCookie(&http.Cookie{Name: "merqa_session", Value: "good"})
	req.AddCookie(&http.Cookie{Name: "__Host-merqa_session", Value: "forged"})
	if signedIn(Middleware(resolve, true), req) {
		t.Error("a plain merqa_session signed in next to a forged secure one")
	}
}

func signedIn(mw func(http.Handler) http.Handler, req *http.Request) bool {
	ok := false
	mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, err := User(r.Context())
		ok = err == nil
	})).ServeHTTP(httptest.NewRecorder(), req)
	return ok
}

// A session cookie left at the old Path=/api comes before the new Path=/ one; a stale one must not
// hide the cookie that holds a live session.
func TestMiddlewareSkipsStaleCookieOfTheSameName(t *testing.T) {
	resolve := func(_ context.Context, token string, _ uuid.UUID) (accounts.Access, error) {
		if token != "good" {
			return accounts.Access{}, accounts.ErrNoSession
		}
		return accounts.Access{UserID: uuid.New()}, nil
	}
	for _, secure := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/account", nil)
		req.AddCookie(&http.Cookie{Name: SessionCookieName(secure), Value: "signed-out"})
		req.AddCookie(&http.Cookie{Name: SessionCookieName(secure), Value: "good"})
		if !signedIn(Middleware(resolve, secure), req) {
			t.Errorf("secure=%v: a stale cookie first hid the live session", secure)
		}
	}
}

// The storefront runs merchant theme code on a sibling host or another port: the same site, so
// its scripts' requests carry the session cookie. Only the Admin's own origin and top-level
// navigations sign in with it.
func TestSessionCountsOnlyFromTheAdminOrigin(t *testing.T) {
	resolve := func(context.Context, string, uuid.UUID) (accounts.Access, error) {
		return accounts.Access{UserID: uuid.New()}, nil
	}
	for _, tc := range []struct {
		method, site, mode, dest string
		signedIn                 bool
	}{
		{"GET", "", "", "", true}, // not a browser's page script
		{"GET", "same-origin", "cors", "empty", true},
		{"POST", "same-origin", "cors", "empty", true},
		{"GET", "none", "navigate", "document", true},
		{"GET", "cross-site", "navigate", "document", true}, // a payment provider's return
		{"GET", "same-site", "navigate", "document", true},
		{"GET", "same-site", "cors", "empty", false},
		{"GET", "same-site", "no-cors", "image", false},
		{"GET", "same-site", "navigate", "iframe", false},
		{"POST", "same-site", "navigate", "document", false},
		{"GET", "cross-site", "no-cors", "script", false},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/account", nil)
		req.AddCookie(&http.Cookie{Name: SecureCookieName, Value: "good"})
		for name, value := range map[string]string{"Sec-Fetch-Site": tc.site, "Sec-Fetch-Mode": tc.mode, "Sec-Fetch-Dest": tc.dest} {
			if value != "" {
				req.Header.Set(name, value)
			}
		}
		if got := signedIn(Middleware(resolve, true), req); got != tc.signedIn {
			t.Errorf("%s site=%q mode=%q dest=%q: signed in %v, want %v", tc.method, tc.site, tc.mode, tc.dest, got, tc.signedIn)
		}
	}
}
