package storefront

import (
	"net/url"
	"testing"
)

func TestParseRouteRejectsBackslashAndControlChars(t *testing.T) {
	for _, raw := range []string{
		`/\evil.com/login`,
		`/products/foo\bar`,
		"/products/foo\r\nSet-Cookie: a=b",
		"/products/foo\x00bar",
	} {
		route, redirect, ok := ParseRoute(raw, url.Values{})
		if ok || redirect != "" || route.Kind != "" {
			t.Fatalf("ParseRoute(%q) = (%+v, %q, %v), want empty/false", raw, route, redirect, ok)
		}
	}
}
