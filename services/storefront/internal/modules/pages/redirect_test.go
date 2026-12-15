package pages

import (
	"net/url"
	"testing"
)

// A Bridge redirect is a local path (with an optional query) or an http(s) URL; the request's
// query follows it, after the target's own parameters (storefront-urls.md "URL redirects").
func TestRedirectTarget(t *testing.T) {
	query := url.Values{"utm_source": {"mail"}, "a": {"1"}}
	for _, c := range []struct{ target, want string }{
		{"/new/", "/new/?a=1&utm_source=mail"},
		{"/new/?sort_by=price", "/new/?sort_by=price&a=1&utm_source=mail"},
		{"/new/?a=2", "/new/?a=2&utm_source=mail"},
		{"/de/neu/", "/de/neu/?a=1&utm_source=mail"},
		{"https://example.com/landing?x=1", "https://example.com/landing?x=1&a=1&utm_source=mail"},
		{"http://example.com", "http://example.com?a=1&utm_source=mail"},
		{"https://example.com/page#section", "https://example.com/page?a=1&utm_source=mail#section"},
	} {
		if got, ok := redirectTarget(c.target, "/old/", query); !ok || got != c.want {
			t.Errorf("%q: %q %v, want %q", c.target, got, ok, c.want)
		}
	}
	if got, ok := redirectTarget("/new/", "/old/", nil); !ok || got != "/new/" {
		t.Errorf("without a query: %q %v", got, ok)
	}
	for _, bad := range []string{"", "/old/", "//evil.example/x", "javascript:alert(1)", "ftp://example.com/x", "/a\\b", "/a\r\nb", "/a b", "/new/#top", "https://user@evil.example/", "https:///nohost", "example.com/x", "https://exa mple.com/"} {
		if got, ok := redirectTarget(bad, "/old/", query); ok {
			t.Errorf("%q was accepted as %q", bad, got)
		}
	}
}
