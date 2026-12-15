package publichttp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublicTransport(t *testing.T) {
	for _, raw := range []string{"http://example.com", "https://user:pw@example.com", "https://example.com:444", "https://127.0.0.1", "https://[::1]", "https://169.254.169.254", "https://192.0.2.1", "https://[::ffff:10.0.0.1]"} {
		req, _ := http.NewRequest("GET", raw, nil)
		if _, err := New(false).Do(req); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, addr := range []string{"10.0.0.1", "100.64.0.1", "192.168.0.1", "198.18.0.1", "224.0.0.1", "0.0.0.0", "fc00::1", "fe80::1", "2001:db8::1"} {
		if publicIP(net.ParseIP(addr)) {
			t.Fatalf("accepted %s", addr)
		}
	}
	if !publicIP(net.ParseIP("1.1.1.1")) {
		t.Fatal("public rejected")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://private.example/", 302)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer server.Close()
	calls := 0
	tr := transport{base: server.Client().Transport.(*http.Transport).Clone(), lookup: func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host == "private.example" {
			return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}, {IP: net.ParseIP("10.0.0.1")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
	}, dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		calls++
		if !strings.HasPrefix(addr, "1.1.1.1:") {
			t.Errorf("not pinned: %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	// Test certificate is trusted, while TLS SNI uses its IP SAN.
	tr.base.TLSClientConfig.ServerName = "127.0.0.1"
	c := client(&tr, true)
	r, err := c.Get("https://public.example/")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if _, err = c.Get("https://public.example/redirect"); err == nil || calls != 2 {
		t.Fatalf("private redirect dialed: calls=%d err=%v", calls, err)
	}
	c = client(&tr, false)
	r, err = c.Get("https://public.example/redirect")
	if err != nil || r.StatusCode != 302 {
		t.Fatalf("signed redirect followed: %v", err)
	}
	r.Body.Close()
}

// Public preflight must negotiate a readable protocol with HTTP/2 origins
// even though DNS pinning installs a per-request dialer after cloning.
func TestPublicTransportHTTP2Origin(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(`{"error":{"code":"store_paused"}}`))
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	c := New(true)
	tr := c.Transport.(*transport)
	// Warm transport defaults as Clone does before the per-request dialer is installed.
	tr.base.Clone()
	tr.base.TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	tr.base.TLSClientConfig.ServerName = "127.0.0.1"
	tr.lookup = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
	}
	tr.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	for range 2 {
		r, err := c.Get("https://public.example/")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil || r.StatusCode != 503 || string(body) != `{"error":{"code":"store_paused"}}` {
			t.Fatalf("unreadable response: status=%d body=%s err=%v", r.StatusCode, body, err)
		}
	}
}

func TestPerHostLimitRefusesOverflowImmediately(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
		w.Write([]byte("slow"))
	}))
	defer slow.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer other.Close()
	client := NewMerchantClientWith(MerchantOptions{Timeout: 5 * time.Second, AllowPrivate: true, PerHost: 2})
	get := func(url string) (string, error) {
		resp, err := client.Get(url)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return string(b), err
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := get(slow.URL); done <- err }()
	}
	<-entered
	<-entered
	started := time.Now()
	if _, err := get(slow.URL); !errors.Is(err, ErrHostBusy) || time.Since(started) > time.Second {
		t.Fatalf("third request to a full host: %v after %v", err, time.Since(started))
	}
	if body, err := get(other.URL); err != nil || body != "ok" {
		t.Fatalf("another host was held up: %q %v", body, err)
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	go func() { <-entered }()
	if body, err := get(slow.URL); err != nil || body != "slow" {
		t.Fatalf("slots not returned: %q %v", body, err)
	}
}

// Wrappers that clone transport defaults (domain/origin's pinned transport)
// must find the pooled transport under the bulkhead, not fall back to
// http.DefaultTransport.
func TestPerHostLimitExposesThePooledTransport(t *testing.T) {
	type based interface{ BaseTransport() *http.Transport }
	for _, allowPrivate := range []bool{true, false} {
		client := NewMerchantClientWith(MerchantOptions{Timeout: time.Second, AllowPrivate: allowPrivate, PerHost: 2})
		base := client.Transport.(based).BaseTransport()
		if base == nil || base.MaxIdleConnsPerHost != 32 {
			t.Fatalf("allowPrivate=%v: base transport %+v", allowPrivate, base)
		}
	}
}

// Every address a public name may not lead to, in each spelling it can arrive in.
func TestPublicIPRefusesEveryNonPublicRange(t *testing.T) {
	for _, addr := range []string{
		"127.0.0.1", "127.255.255.254", "10.255.255.255", "172.16.0.1", "172.31.255.255", "192.168.255.255",
		"169.254.169.254", "169.254.0.1", "100.100.100.200", "192.0.0.192", "168.63.129.16", "255.255.255.255", "239.255.255.250",
		"::", "::1", "::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:168.63.129.16", "::10.0.0.1",
		"fd00:ec2::254", "fec0::1", "ff02::1", "64:ff9b::a00:1", "64:ff9b:1::a00:1", "2002:a00:1::1", "2001::1", "2001:db8::1", "100::1",
	} {
		if publicIP(net.ParseIP(addr)) {
			t.Errorf("accepted %s", addr)
		}
	}
	for _, addr := range []string{"8.8.8.8", "168.63.129.15", "168.63.129.17", "2606:4700:4700::1111", "::ffff:8.8.8.8"} {
		if !publicIP(net.ParseIP(addr)) {
			t.Errorf("refused %s", addr)
		}
	}
	if publicIP(nil) || publicIP(net.IP{1, 2, 3}) {
		t.Error("accepted a malformed address")
	}
	for _, raw := range []string{
		"https://[fd00:ec2::254]/", "https://[fe80::1]/", "https://[64:ff9b::a00:1]/", "https://168.63.129.16/", "https://0.0.0.0/",
		"https://example.com:80/", "https://example.com:8443/", "https://example.com:0/", "https://@example.com/", "https://example.com/#f",
		"https:///path", "HTTP://example.com/", "ftp://example.com/", "//example.com/", "example.com", "",
	} {
		if ValidateURL(raw) == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, raw := range []string{"https://example.com/", "https://example.com:443/a?b=c", "https://[2606:4700:4700::1111]/"} {
		if ValidateURL(raw) != nil {
			t.Errorf("refused %q", raw)
		}
	}
}

// A name is judged by what it resolves to for this connection, not by how it is written and not by an
// earlier answer: numeric spellings, zones and a resolver that changes its answer all end at the same check.
func TestPublicTransportJudgesTheResolvedAddressEveryTime(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer server.Close()
	answers := map[string][]string{
		"2130706433": {"127.0.0.1"}, "0x7f.0.0.1": {"127.0.0.1"}, "0177.0.0.1": {"127.0.0.1"}, "127.1": {"127.0.0.1"},
		"localhost": {"127.0.0.1", "::1"}, "localhost.": {"127.0.0.1"}, "metadata.example": {"169.254.169.254"},
		"v6.example": {"fd00:ec2::254"}, "mapped.example": {"::ffff:10.0.0.1"}, "empty.example": {},
	}
	lookups, dials, rebound := 0, 0, false
	tr := transport{base: server.Client().Transport.(*http.Transport).Clone(), lookup: func(_ context.Context, host string) ([]net.IPAddr, error) {
		lookups++
		if host == "rebind.example" {
			if rebound {
				return []net.IPAddr{{IP: net.ParseIP("10.0.0.1")}}, nil
			}
			rebound = true
			return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
		}
		if host == "fe80::1%eth0" {
			return []net.IPAddr{{IP: net.ParseIP("fe80::1"), Zone: "eth0"}}, nil
		}
		list, ok := answers[host]
		if !ok {
			t.Errorf("unexpected lookup of %q", host)
		}
		out := []net.IPAddr{}
		for _, a := range list {
			out = append(out, net.IPAddr{IP: net.ParseIP(a)})
		}
		return out, nil
	}, dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials++
		if !strings.HasPrefix(addr, "1.1.1.1:443") {
			t.Errorf("dialed %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	tr.base.TLSClientConfig.ServerName = "127.0.0.1"
	c := client(&tr, false)
	for _, raw := range []string{
		"https://2130706433/", "https://0x7f.0.0.1/", "https://0177.0.0.1/", "https://127.1/", "https://localhost/", "https://localhost./",
		"https://metadata.example/", "https://v6.example/", "https://mapped.example/", "https://empty.example/", "https://[fe80::1%25eth0]/",
	} {
		if _, err := c.Get(raw); !errors.Is(err, ErrUnsafe) {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if dials != 0 {
		t.Fatalf("%d connections opened to refused names", dials)
	}
	// DNS rebinding: the first answer is public and is the address dialed; the changed answer is refused
	// on the next request because nothing is reused, neither the answer nor the connection.
	before := lookups
	r, err := c.Get("https://rebind.example/")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if _, err = c.Get("https://rebind.example/"); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("a rebound name: %v", err)
	}
	if dials != 1 || lookups != before+2 {
		t.Fatalf("dials=%d lookups=%d, want one connection and a lookup for each request", dials, lookups-before)
	}
}
