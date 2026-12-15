package clientip

import (
	"net/http/httptest"
	"testing"
)

func TestFromEnvReadsTrustedProxiesAndHeader(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "10.0.0.0/8, 2001:db8::1, ::ffff:192.0.2.0/120")
	t.Setenv("CLIENT_IP_HEADER", "cf-connecting-ip")
	r, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if r.Header() != "Cf-Connecting-Ip" {
		t.Errorf("header %q", r.Header())
	}
	for peer, want := range map[string]string{"10.2.3.4:1": "203.0.113.9", "[2001:db8::1]:1": "203.0.113.9", "192.0.2.77:1": "203.0.113.9", "127.0.0.1:1": "127.0.0.1"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = peer
		req.Header.Set("CF-Connecting-IP", "203.0.113.9")
		if got := r.RequestKey(req); got != want {
			t.Errorf("peer %s: %q, want %q", peer, got, want)
		}
	}
	for _, bad := range [][2]string{{"10.0.0.0/33", ""}, {"proxy.example", ""}, {"", "X Forwarded"}, {"", "X-Real-IP:"}} {
		if _, err := Parse(bad[0], bad[1]); err == nil {
			t.Errorf("Parse(%q, %q) accepted", bad[0], bad[1])
		}
	}
}
