package platformhttp

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"tabcommerce.io/platform/clientip"
)

func clientKey(t *testing.T, resolver clientip.Resolver, peer string, header string, values ...string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = peer
	for _, value := range values {
		req.Header.Add(header, value)
	}
	return ClientKey(humatest.NewContext(nil, req, httptest.NewRecorder()), resolver)
}

func parseResolver(t *testing.T, trusted, header string) clientip.Resolver {
	t.Helper()
	resolver, err := clientip.Parse(trusted, header)
	if err != nil {
		t.Fatal(err)
	}
	return resolver
}

func TestClientIPUsesForwardedAddressFromTrustedProxy(t *testing.T) {
	defaults := clientip.Resolver{}
	proxies := parseResolver(t, "10.0.0.0/8, 198.51.100.7", "")
	cloudflare := parseResolver(t, "", "CF-Connecting-IP")
	for name, c := range map[string]struct {
		resolver clientip.Resolver
		peer     string
		header   string
		values   []string
		want     string
	}{
		"loopback proxy, one hop":                     {defaults, "127.0.0.1:5000", "X-Forwarded-For", []string{"203.0.113.9"}, "203.0.113.9"},
		"rightmost untrusted hop wins over spoofed":   {defaults, "127.0.0.1:5000", "X-Forwarded-For", []string{"6.6.6.6, 203.0.113.9"}, "203.0.113.9"},
		"IPv6 loopback proxy":                         {defaults, "[::1]:5000", "X-Forwarded-For", []string{"203.0.113.9"}, "203.0.113.9"},
		"trusted hops are skipped":                    {proxies, "10.1.2.3:443", "X-Forwarded-For", []string{"6.6.6.6, 203.0.113.9, 198.51.100.7", "10.9.9.9"}, "203.0.113.9"},
		"hop with a port":                             {defaults, "127.0.0.1:5000", "X-Forwarded-For", []string{"203.0.113.9:4711"}, "203.0.113.9"},
		"configured single-valued header":             {cloudflare, "127.0.0.1:5000", "Cf-Connecting-Ip", []string{"203.0.113.9"}, "203.0.113.9"},
		"other header ignored when one is configured": {cloudflare, "127.0.0.1:5000", "X-Forwarded-For", []string{"203.0.113.9"}, "127.0.0.1"},
		"garbage falls back to the peer":              {defaults, "127.0.0.1:5000", "X-Forwarded-For", []string{"not-an-address"}, "127.0.0.1"},
		"no header falls back to the peer":            {defaults, "127.0.0.1:5000", "", nil, "127.0.0.1"},
	} {
		if got := clientKey(t, c.resolver, c.peer, c.header, c.values...); got != c.want {
			t.Errorf("%s: key %q, want %q", name, got, c.want)
		}
	}
	// Two clients behind the same proxy get different keys.
	if clientKey(t, defaults, "127.0.0.1:1", "X-Forwarded-For", "203.0.113.1") == clientKey(t, defaults, "127.0.0.1:1", "X-Forwarded-For", "203.0.113.2") {
		t.Error("two forwarded clients share a key")
	}
}

func TestClientIPIgnoresForwardedHeaderFromUntrustedPeer(t *testing.T) {
	defaults := clientip.Resolver{}
	cloudflare := parseResolver(t, "", "CF-Connecting-IP")
	if got := clientKey(t, defaults, "192.0.2.1:1234", "X-Forwarded-For", "203.0.113.9"); got != "192.0.2.1" {
		t.Errorf("spoofed X-Forwarded-For from a direct client: %q", got)
	}
	if got := clientKey(t, cloudflare, "192.0.2.1:1234", "CF-Connecting-IP", "203.0.113.9"); got != "192.0.2.1" {
		t.Errorf("spoofed CF-Connecting-IP from a direct client: %q", got)
	}
	// A peer outside the configured list is not trusted, even loopback once the list is replaced.
	if got := clientKey(t, parseResolver(t, "10.0.0.0/8", ""), "127.0.0.1:1234", "X-Forwarded-For", "203.0.113.9"); got != "127.0.0.1" {
		t.Errorf("loopback trusted after TRUSTED_PROXIES replaced it: %q", got)
	}
}

func TestClientIPGroupsIPv6By64(t *testing.T) {
	defaults := clientip.Resolver{}
	a := clientKey(t, defaults, "[2001:db8:1:2:aaaa::1]:443", "")
	b := clientKey(t, defaults, "[2001:db8:1:2:bbbb:cccc:dddd:2]:443", "")
	other := clientKey(t, defaults, "[2001:db8:1:3::1]:443", "")
	if a != b || a != "2001:db8:1:2::/64" {
		t.Errorf("one /64 gives two keys: %q %q", a, b)
	}
	if other == a {
		t.Errorf("two /64s share key %q", a)
	}
	if got := clientKey(t, defaults, "127.0.0.1:1", "X-Forwarded-For", "2001:db8:1:2::77"); got != a {
		t.Errorf("forwarded IPv6 client: %q, want %q", got, a)
	}
	if got := clientKey(t, defaults, "[::ffff:203.0.113.5]:80", ""); got != "203.0.113.5" {
		t.Errorf("IPv4-mapped peer: %q", got)
	}
	if got := clientKey(t, defaults, "[::ffff:127.0.0.1]:80", "X-Forwarded-For", "::ffff:203.0.113.6"); got != "203.0.113.6" {
		t.Errorf("IPv4-mapped trusted proxy and client: %q", got)
	}
}
