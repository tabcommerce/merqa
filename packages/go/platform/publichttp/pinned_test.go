package publichttp

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPinnedTransport(t *testing.T) {
	var host, sni string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host = r.Host
		sni = r.TLS.ServerName
		_, _ = w.Write([]byte("origin"))
	}))
	defer server.Close()
	base := server.Client().Transport.(*http.Transport).Clone()
	base.TLSClientConfig = base.TLSClientConfig.Clone()
	// Test CA's certificate covers example.com. Keep certificate verification on.
	base.TLSClientConfig.InsecureSkipVerify = false
	tr := NewPinnedTransport(base, func(context.Context, string) (string, error) { return "8.8.8.8", nil })
	tr.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "8.8.8.8:443" {
			t.Fatalf("pin ignored: %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	req, _ := http.NewRequest("GET", "https://example.com/wp-json/", nil)
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if host != "example.com" || sni != "example.com" || string(data) != "origin" {
		t.Fatalf("%q %q %q", host, sni, data)
	}
	for _, ip := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "::1", "::ffff:127.0.0.1", "64:ff9b::808:808", "not-an-ip"} {
		tr := NewPinnedTransport(base, func(context.Context, string) (string, error) { return ip, nil })
		if _, err := tr.RoundTrip(req); err == nil {
			t.Fatalf("unsafe pin %s", ip)
		}
	}
	req.URL.Scheme = "http"
	if _, err := tr.RoundTrip(req); err == nil {
		t.Fatal("unencrypted pin accepted")
	}
	req.URL.Scheme = "https"
	req.Host = "other.example"
	if _, err := tr.RoundTrip(req); err == nil {
		t.Fatal("Host override accepted")
	}
	if !strings.Contains(ErrUnsafe.Error(), "HTTPS") {
		t.Fatal(ErrUnsafe)
	}
}
