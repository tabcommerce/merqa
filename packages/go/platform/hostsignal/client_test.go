package hostsignal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestHostConfigurationAndRedirectBoundary(t *testing.T) {
	for _, endpoint := range []string{"http://example.test/engine/store/purges", "https://user@example.test/purges", "https://example.test/purges?token=x"} {
		if _, err := New(endpoint, "token", nil); err == nil {
			t.Errorf("accepted %q", endpoint)
		}
	}
	if c, err := FromEnv(func(string) string { return "" }); err != nil || c != nil {
		t.Fatal("unconfigured Host must be disabled")
	}
	var calls atomic.Int32
	host := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/target" {
			t.Error("redirect forwarded the store credential")
			w.WriteHeader(200)
			return
		}
		http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
	}))
	defer host.Close()
	c, err := New(host.URL, "store-token", host.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	code, err := c.Purge(context.Background(), "event", 1)
	if err != nil || code != http.StatusTemporaryRedirect || calls.Load() != 1 {
		t.Fatalf("redirect: %d %d %v", code, calls.Load(), err)
	}
}
