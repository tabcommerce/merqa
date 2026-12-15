package bootstrap

import (
	"log/slog"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

// Theme pages carry no page policy of their own: the store has no merchant
// script setting that could add sources or hashes to one. Checkout and account
// pages keep their strict nonce policies, request after request.
func TestStorefrontCSPBaseline(t *testing.T) {
	db := pgtest.Pool(t)
	host := "csp.test"
	seedStore(t, db, host, "Demo")
	key, _ := sealedbox.GenerateKey()
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", PreviewDomain: "preview.test", AdminOrigin: "https://admin.test"}, Logger: slog.Default(), DB: db, Now: time.Now, SealingKey: key}
	router := withTestWorker(t, NewRouter(sc, NewModules(sc)))
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/", "/cart"} {
		w := get(path)
		if policies := w.Header().Values("Content-Security-Policy"); w.Code != 200 || len(policies) != 0 {
			t.Errorf("%s: status %d, theme page policy %q", path, w.Code, policies)
		}
	}
	// The checkout and account pages answer with their own policies, unchanged.
	const strict = "default-src 'none'; script-src 'self'; style-src 'self' 'nonce-N'; img-src 'self' https: http: data:; font-src 'self' https: http: data:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	nonce := regexp.MustCompile(`'nonce-[^']+'`)
	for _, path := range []string{"/checkout", "/account"} {
		for range 2 {
			w := get(path)
			policies := w.Header().Values("Content-Security-Policy")
			if w.Code != 200 || len(policies) != 1 || nonce.ReplaceAllString(policies[0], "'nonce-N'") != strict {
				t.Fatalf("%s: status %d, policy %q", path, w.Code, policies)
			}
		}
	}
}
