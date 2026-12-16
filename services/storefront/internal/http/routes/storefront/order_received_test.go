package storefront

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/storefront/internal/modules/cachepolicy"
	"tabcommerce.io/storefront/internal/modules/pages"
)

// TestOrderPageResponse: a private page is never cached, indexed or referred
// onward and carries no cache tags; the verification form is accepted only
// from the page's own origin.
func TestOrderPageResponse(t *testing.T) {
	w := httptest.NewRecorder()
	pageHeaders(w.Header(), pages.Result{Status: 200, Dynamic: true, Private: true, Tags: []string{"store:x"}})
	for name, want := range map[string]string{"Cache-Control": "private, no-store", "X-Robots-Tag": "noindex", "Referrer-Policy": "same-origin", "Cache-Tag": ""} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	w = httptest.NewRecorder()
	pageHeaders(w.Header(), pages.Result{Status: 200, Tags: []string{"store:x"}})
	if w.Header().Get("Cache-Control") != "public, max-age=0, s-maxage=3600" || w.Header().Get("Cache-Tag") != "store:x" || w.Header().Get("Referrer-Policy") != "" {
		t.Errorf("public page headers changed: %v", w.Header())
	}

	for _, tc := range []struct {
		origin, site string
		secure, ok   bool
	}{
		{"https://shop.test", "", true, true},
		{"http://shop.test", "", false, true},
		{"https://evil.test", "", true, false},
		{"", "same-origin", true, true},
		{"", "cross-site", true, false},
		{"", "", true, false},
		{"http://shop.test", "", true, false},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://shop.test/checkout/order-received/7/?key=k", strings.NewReader("email=a@b.test"))
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			r.Header.Set("Sec-Fetch-Site", tc.site)
		}
		if got := sameOrigin(r, tc.secure); got != tc.ok {
			t.Errorf("origin %q site %q secure %v = %v", tc.origin, tc.site, tc.secure, got)
		}
	}
}

func TestProductPriceCacheLifetime(t *testing.T) {
	now := time.Unix(2000000000, 500000000)
	for _, tc := range []struct {
		name     string
		boundary int64
		want     string
	}{
		{"no scheduled display change", 0, "public, max-age=0, s-maxage=3600, stale-while-revalidate=60"},
		{"distant boundary", now.Unix() + 7200, "public, max-age=0, s-maxage=3600, must-revalidate"},
		{"boundary inside normal stale window", now.Unix() + 3610, "public, max-age=0, s-maxage=3600, must-revalidate"},
		{"ten minutes, rounded down", now.Unix() + 600, "public, max-age=0, s-maxage=599, must-revalidate"},
		{"during last fraction", now.Unix() + 1, "no-store"},
		{"render finished past boundary", now.Unix(), "no-store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := cachepolicy.Wrap(rec, httptest.NewRequest(http.MethodGet, "/products/shirt", nil), false, nil)
			pageHeadersAt(w.Header(), pages.Result{Status: 200, PriceValidUntil: tc.boundary}, now)
			w.WriteHeader(http.StatusOK)
			if got := rec.Result().Header.Get("Cache-Control"); got != tc.want {
				t.Fatalf("Cache-Control %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMissingPageCannotBeIndexed(t *testing.T) {
	h := http.Header{}
	pageHeaders(h, pages.Result{Status: http.StatusNotFound})
	if h.Get("X-Robots-Tag") != "noindex" {
		t.Fatal(h)
	}
}
