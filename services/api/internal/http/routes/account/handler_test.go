package account_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/account"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestInstanceReportsRegistration(t *testing.T) {
	for _, open := range []bool{false, true} {
		deps := accounts.Deps{DB: pgtest.IsolatedPool(t), Now: time.Now, OpenRegistration: open, MultiStore: open, SetupToken: "secret"}
		if open {
			// Open registration needs account mail.
			deps.Mail = newCapturedMail()
		}
		s := accounts.New(deps)
		r := chi.NewRouter()
		account.NewHandler(s, false).Register(openapi.NewAPI(r, "development", slog.Default()))
		check := func(want string) {
			t.Helper()
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/instance", nil))
			var out struct {
				Data struct {
					Registration string `json:"registration"`
					Multi        bool   `json:"multi_store"`
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 || out.Data.Registration != want || out.Data.Multi != open {
				t.Fatalf("instance: %d %s", w.Code, w.Body.String())
			}
		}
		before, after := "setup", "closed"
		if open {
			before, after = "open", "open"
		}
		check(before)
		if _, _, err := s.SignUp(context.Background(), "Owner", "owner@example.test", "long password", "secret"); err != nil {
			t.Fatal(err)
		}
		check(after)
	}
}
func TestRegistrationErrorsHaveStableCodes(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	request := func(config, token string, want int, code string) {
		t.Helper()
		s := accounts.New(accounts.Deps{DB: db, Now: time.Now, SetupToken: config})
		r := chi.NewRouter()
		account.NewHandler(s, false).Register(openapi.NewAPI(r, "development", slog.Default()))
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/account/sign-up", strings.NewReader(`{"name":"Owner","email":"owner@example.test","password":"long password","setup_token":"`+token+`"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want || !strings.Contains(w.Body.String(), code) {
			t.Fatalf("signup: %d %s", w.Code, w.Body.String())
		}
		if want == 201 && len(w.Result().Cookies()) != 1 {
			t.Fatal("missing session cookie")
		}
	}
	request("", "", 403, "setup_token_unconfigured")
	request("secret", "", 403, "setup_token_invalid")
	request("secret", "wrong", 403, "setup_token_invalid")
	request("secret", "secret", 201, "owner@example.test")
	request("secret", "secret", 403, "registration_closed")
}

// Sign-in is limited per client address and per account email, whether or
// not the account exists; a throttled request never reaches the password check.
func TestSignInLimitedPerClientAndAccount(t *testing.T) {
	s := accounts.New(accounts.Deps{DB: pgtest.IsolatedPool(t), Now: time.Now})
	r := chi.NewRouter()
	account.NewHandler(s, false).Register(openapi.NewAPI(r, "development", slog.Default()))
	signIn := func(peer, email string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/account/sign-in", strings.NewReader(`{"email":"`+email+`","password":"guessed password"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = peer
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	// One account guessed from many addresses.
	for i := range account.SignInsPerAccount {
		if w := signIn(fmt.Sprintf("198.51.100.%d:1000", i+1), "Victim@example.test"); w.Code != 401 {
			t.Fatalf("attempt %d on the account: %d %s", i+1, w.Code, w.Body.String())
		}
	}
	if w := signIn("198.51.100.200:1000", " victim@example.test"); w.Code != 429 || !strings.Contains(w.Body.String(), "sign_in_throttled") {
		t.Fatalf("the account past its limit: %d %s", w.Code, w.Body.String())
	}
	// One address guessing many accounts.
	for i := range account.SignInsPerClient {
		if w := signIn("203.0.113.7:2000", fmt.Sprintf("user%d@example.test", i)); w.Code != 401 {
			t.Fatalf("attempt %d from the client: %d %s", i+1, w.Code, w.Body.String())
		}
	}
	if w := signIn("203.0.113.7:2000", "fresh@example.test"); w.Code != 429 || !strings.Contains(w.Body.String(), "sign_in_throttled") {
		t.Fatalf("the client past its limit: %d %s", w.Code, w.Body.String())
	}
	// Others are unaffected.
	if w := signIn("203.0.113.8:2000", "fresh@example.test"); w.Code != 401 {
		t.Fatalf("another client and account: %d %s", w.Code, w.Body.String())
	}
}

func TestAccountLocale(t *testing.T) {
	pool := pgtest.IsolatedPool(t)
	s := accounts.New(accounts.Deps{DB: pool, Now: time.Now, SetupToken: "secret"})
	ctx := context.Background()
	member, _, err := s.SignUp(ctx, "Owner", "owner@example.com", "a long password", "secret")
	if err != nil {
		t.Fatal(err)
	}
	var other uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, name, password_hash, locale) VALUES ('other@example.com', 'Other', 'x', 'fr') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	// Stands in for the session middleware: the header names the signed-in user.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if id, err := uuid.Parse(req.Header.Get("X-Test-User")); err == nil {
				req = req.WithContext(identity.WithStore(req.Context(), id, uuid.Nil))
			}
			next.ServeHTTP(w, req)
		})
	})
	account.NewHandler(s, false).Register(openapi.NewAPI(r, "development", slog.Default()))
	call := func(method, body string, user uuid.UUID) (int, *string) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/account", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if user != uuid.Nil {
			req.Header.Set("X-Test-User", user.String())
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out struct {
			Data struct {
				Locale *string `json:"locale"`
			}
		}
		if w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("%s: %s", method, w.Body.String())
			}
		}
		return w.Code, out.Data.Locale
	}
	if code, locale := call("GET", "", member.ID); code != 200 || locale != nil {
		t.Fatalf("new member: %d %v", code, locale)
	}
	if code, locale := call("PATCH", `{"locale":"de"}`, member.ID); code != 200 || locale == nil || *locale != "de" {
		t.Fatalf("save de: %d %v", code, locale)
	}
	if code, locale := call("GET", "", member.ID); code != 200 || locale == nil || *locale != "de" {
		t.Fatalf("read de: %d %v", code, locale)
	}
	if code, _ := call("PATCH", `{"locale":"zh-CN"}`, member.ID); code != 200 {
		t.Fatalf("save zh-CN: %d", code)
	}
	for _, bad := range []string{`{"locale":"ja"}`, `{"locale":"zh"}`, `{"locale":""}`, `{}`} {
		if code, _ := call("PATCH", bad, member.ID); code != 422 && code != 400 {
			t.Fatalf("%s: %d", bad, code)
		}
	}
	if code, locale := call("GET", "", member.ID); code != 200 || locale == nil || *locale != "zh-CN" {
		t.Fatalf("refused values changed the locale: %d %v", code, locale)
	}
	if code, locale := call("PATCH", `{"locale":"auto"}`, member.ID); code != 200 || locale != nil {
		t.Fatalf("automatic: %d %v", code, locale)
	}
	if code, _ := call("PATCH", `{"locale":"es"}`, uuid.Nil); code != 401 {
		t.Fatalf("unauthenticated: %d", code)
	}
	if code, locale := call("GET", "", other); code != 200 || locale == nil || *locale != "fr" {
		t.Fatalf("another member changed: %d %v", code, locale)
	}
}
