package account_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/account"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/platform/pgtest"
)

// capturedMail hands over each emailed code; recovery codes are sent in the
// background, so the test waits for them.
type capturedMail struct{ codes chan string }

func newCapturedMail() *capturedMail { return &capturedMail{codes: make(chan string, 64)} }

func (m *capturedMail) SendAccountCode(_ context.Context, _, _, code, _ string) error {
	m.codes <- code
	return nil
}

func (m *capturedMail) next(t *testing.T) string {
	t.Helper()
	select {
	case code := <-m.codes:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("no code emailed")
		return ""
	}
}

func TestAccountEmailHTTPBoundary(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	mail := newCapturedMail()
	s := accounts.New(accounts.Deps{DB: db, Now: time.Now, OpenRegistration: true, Mail: mail})
	r := chi.NewRouter()
	r.Use(identity.Middleware(s.Resolve, false))
	account.NewHandler(s, false).Register(openapi.NewAPI(r, "development", slog.Default()))
	call := func(path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/api/v1/account/"+path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	w := call("sign-up", map[string]string{"name": "Owner", "email": "owner@example.test", "password": "secure password"}, nil)
	if w.Code != 202 || len(w.Result().Cookies()) != 0 || !strings.Contains(w.Body.String(), `"verification_required":true`) {
		t.Fatal("sign-up challenge", w.Code, w.Header(), w.Body.String())
	}
	if w = call("verify-email", map[string]string{"email": "owner@example.test", "code": "12345"}, nil); w.Code != 422 {
		t.Fatal("code format", w.Code)
	}
	code := mail.next(t)
	if w = call("verify-email", map[string]string{"email": "owner@example.test", "code": code}, nil); w.Code != 200 || len(w.Result().Cookies()) != 1 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("verify", w.Code, w.Body.String())
	}
	session := w.Result().Cookies()[0]
	if w = call("verify-email", map[string]string{"email": "owner@example.test", "code": code}, nil); w.Code != 400 || !strings.Contains(w.Body.String(), "account_code_invalid") {
		t.Fatal("replay", w.Code, w.Body.String())
	}
	known := call("recover", map[string]string{"email": "owner@example.test"}, nil)
	unknown := call("recover", map[string]string{"email": "unknown@example.test"}, nil)
	if known.Code != 200 || unknown.Code != known.Code || known.Body.String() != unknown.Body.String() {
		t.Fatal("account enumeration", known.Code, unknown.Code)
	}
	code = mail.next(t)
	resendKnown := call("verification", map[string]string{"email": "owner@example.test"}, nil)
	resendUnknown := call("verification", map[string]string{"email": "unknown@example.test"}, nil)
	if resendKnown.Code != 200 || resendKnown.Body.String() != resendUnknown.Body.String() {
		t.Fatal("resend enumeration", resendKnown.Code, resendUnknown.Code)
	}
	if w = call("reset-password", map[string]string{"email": "owner@example.test", "code": code, "password": "short"}, nil); w.Code != 422 {
		t.Fatal("password validation", w.Code)
	}
	if w = call("reset-password", map[string]string{"email": "owner@example.test", "code": code, "password": "new secure password"}, nil); w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatal("reset signs in", w.Code, w.Body.String())
	}
	req := httptest.NewRequest("GET", "/api/v1/account", nil)
	req.AddCookie(session)
	got := httptest.NewRecorder()
	r.ServeHTTP(got, req)
	if got.Code != 401 {
		t.Fatal("old session survived", got.Code)
	}
	for i := 0; i < 20; i++ {
		w = call("recover", map[string]string{"email": "unknown@example.test"}, nil)
	}
	if w.Code != 429 {
		t.Fatal("request limit missing", w.Code)
	}
}

func TestAccountMailLimitKeysOnForwardedClient(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	s := accounts.New(accounts.Deps{DB: db, Now: time.Now, OpenRegistration: true, Mail: newCapturedMail()})
	r := chi.NewRouter()
	account.NewHandler(s, false).Register(openapi.NewAPI(r, "development", slog.Default()))
	ask := func(peer, forwarded string) int {
		req := httptest.NewRequest("POST", "/api/v1/account/recover", strings.NewReader(`{"email":"unknown@example.test"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = peer
		if forwarded != "" {
			req.Header.Set("X-Forwarded-For", forwarded)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	// Both clients reach the API through the same local reverse proxy.
	for i := range 20 {
		if code := ask("127.0.0.1:40000", "203.0.113.1"); code != 200 {
			t.Fatalf("request %d from the first client: %d", i+1, code)
		}
	}
	if code := ask("127.0.0.1:40000", "203.0.113.1"); code != 429 {
		t.Fatalf("the first client past its limit: %d", code)
	}
	if code := ask("127.0.0.1:40001", "203.0.113.2"); code != 200 {
		t.Fatalf("a second client behind the same proxy shares the first client's bucket: %d", code)
	}
	// A direct client cannot pick a bucket by sending the header itself.
	for range 20 {
		ask("192.0.2.50:1234", "198.51.100.1")
	}
	if code := ask("192.0.2.50:1234", "198.51.100.2"); code != 429 {
		t.Fatalf("a spoofed X-Forwarded-For escaped the direct client's limit: %d", code)
	}
}
