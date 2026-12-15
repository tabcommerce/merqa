package bootstrap

import (
	"net/http/httptest"
	"testing"
)

// The consent page is the console shell at another address. Pin its framing and
// caching headers for the exact URL an attacker would frame.
func TestReviewConsentPageCannotBeFramed(t *testing.T) {
	console, err := adminFiles(adminDist(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/oauth/authorize", "/oauth/authorize?client_id=https%3A%2F%2Fexample.org%2Fapp&response_type=code", "/settings/apps?client_id=https%3A%2F%2Fexample.org%2Fapp"} {
		w := httptest.NewRecorder()
		console.ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		h := w.Header()
		if w.Code != 200 || h.Get("Content-Security-Policy") != "frame-ancestors 'self'" || h.Get("X-Frame-Options") != "SAMEORIGIN" || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %v", target, w.Code, h)
		}
	}
}
