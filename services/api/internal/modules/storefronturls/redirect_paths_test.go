package storefronturls

import "testing"

func TestRedirectPathAndTargetRules(t *testing.T) {
	for _, raw := range []string{"x", "//other/a", "/a//b", "/%61pi/x", "/%2e./b", "/foo%2fbar", "/%255c", "/cart/x", "/admin/x", "/__merqa/x", "/.well-known/x", "/wp-login.php", "/account/a", "/checkout", "/checkouts/recover/1", "/x?y", "/x#f", "/x\\x", "/x%00", "/x%", "/%ff"} {
		if _, ok := redirectPath(raw); ok {
			t.Errorf("invalid source %q accepted", raw)
		}
	}
	for raw, want := range map[string]string{"/a%62": "/ab", "/résumé": "/résumé", "/p.png": "/p.png", "/": "/"} {
		if got, ok := redirectPath(raw); !ok || got != want {
			t.Errorf("source %q = %q, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"ftp://host/a", "https:///nohost", "https://user@shop.test", "https://host:99999", "https://bad\\host", "https://host/\nq", "https://host/a b", "/%2f/", "/checkout?x=1", "/x#fragment", "/x?", "/x?a=\u00a0", "//host/x"} {
		if _, _, ok := redirectTarget(raw); ok {
			t.Errorf("invalid target %q accepted", raw)
		}
	}
	for raw, want := range map[string][2]string{"/pr%6fd?q=a%20b": {"/prod?q=a%20b", "/prod"}, "https://other.test:8443/path?q=x#frag": {"https://other.test:8443/path?q=x#frag", ""}} {
		got, path, ok := redirectTarget(raw)
		if !ok || got != want[0] || path != want[1] {
			t.Errorf("target %q = %q %q, %v", raw, got, path, ok)
		}
	}
}
