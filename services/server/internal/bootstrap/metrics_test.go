package bootstrap

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"tabcommerce.io/platform/enginemetrics"
)

func TestMetricsAccess(t *testing.T) {
	s := new(enginemetrics.Snapshot)
	s.Lease(true)
	t.Setenv("METRICS_ADDR", "")
	if ctx, closeMetrics, err := startMetrics(t.Context(), nil, nil); err != nil || enginemetrics.FromContext(ctx) != nil {
		t.Fatal("enabled by default")
	} else {
		closeMetrics()
	}
	for _, token := range []string{"", " ", "two words"} {
		if _, err := metricsHandler(token, s); err == nil {
			t.Fatal("missing or malformed token")
		}
	}
	h, err := metricsHandler("secret", s)
	if err != nil {
		t.Fatal(err)
	}
	for _, auth := range [][]string{nil, {"secret"}, {"Bearer bad"}, {"Bearer secret", "Bearer secret"}, {"Bearer secret"}} {
		r := httptest.NewRequest("GET", "/metrics?token=secret", nil)
		r.Header["Authorization"] = auth
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if len(auth) == 1 && auth[0] == "Bearer secret" {
			if w.Code != 200 || !strings.Contains(w.Body.String(), "merqa_lease_held 1\n") || strings.Contains(w.Body.String(), "secret") || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(w.Code)
			}
		} else if w.Code != 401 || strings.Contains(w.Body.String(), "merqa_") {
			t.Fatal(w.Code)
		}
	}
}

func TestMetricsAddress(t *testing.T) {
	for _, tc := range []struct {
		name string
		host string
		ips  []string
		err  error
		want string
	}{
		{"Fly first IPv6", "fly-local-6pn", []string{"fd12::1", "10.0.0.1"}, nil, "[fd12::1]:9091"},
		{"Docker first IPv4", "merqa", []string{"172.18.0.5", "fd12::1"}, nil, "172.18.0.5:9091"},
		{"loopback", "localhost", []string{"127.0.0.1", "::1"}, nil, "127.0.0.1:9091"},
		{"public", "merqa", []string{"192.0.2.1"}, nil, ""},
		{"mixed", "merqa", []string{"10.0.0.1", "2001:db8::1"}, nil, ""},
		{"wildcard IPv4", "merqa", []string{"0.0.0.0"}, nil, ""},
		{"wildcard IPv6", "merqa", []string{"::"}, nil, ""},
		{"empty", "merqa", nil, nil, ""},
		{"failure", "merqa", nil, errors.New("lookup failed"), ""},
		{"partial failure", "merqa", []string{"10.0.0.1"}, errors.New("incomplete"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
				calls++
				if network != "ip" || host != tc.host {
					t.Fatalf("lookup %q %q", network, host)
				}
				var ips []netip.Addr
				for _, s := range tc.ips {
					ips = append(ips, netip.MustParseAddr(s))
				}
				return ips, tc.err
			}
			got, err := metricsAddress(t.Context(), tc.host+":9091", lookup)
			if calls != 1 {
				t.Fatalf("lookups %d", calls)
			}
			if tc.want == "" {
				if err == nil || got.IsValid() {
					t.Fatalf("accepted %v", got)
				}
			} else if err != nil || got.String() != tc.want {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
	noLookup := func(context.Context, string, string) ([]netip.Addr, error) {
		t.Fatal("unexpected lookup")
		return nil, nil
	}
	for _, addr := range []string{"0.0.0.0:9091", "[::]:9091", ":9091", "*:9091", "8.8.8.8:9091", "169.254.1.1:99", "127.0.0.1:0", "merqa:65536", "merqa:http", "merqa", "[fd12::1%eth0]:99"} {
		if _, err := metricsAddress(t.Context(), addr, noLookup); err == nil {
			t.Fatal(addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:9091", "10.0.0.1:99", "[::1]:99", "[fd12::1]:99"} {
		if got, err := metricsAddress(t.Context(), addr, noLookup); err != nil || got.String() != addr {
			t.Fatal(addr, got, err)
		}
	}
}
