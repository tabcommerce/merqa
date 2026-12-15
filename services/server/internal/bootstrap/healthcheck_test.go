package bootstrap

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// In the single-host layout the storefront stays HTTP while only Admin uses TLS.
func TestHealthcheckSplitTLS(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(204)
		case "/readyz":
			w.WriteHeader(200)
		default:
			if r.Host == "shop.test" {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(421)
		}
	})
	shop := httptest.NewServer(handler)
	defer shop.Close()
	admin := httptest.NewTLSServer(handler)
	defer admin.Close()
	cert := filepath.Join(t.TempDir(), "admin.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: admin.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LISTEN_ADDR", shop.Listener.Addr().String())
	t.Setenv("MERQA_ADMIN_LISTEN_ADDR", admin.Listener.Addr().String())
	t.Setenv("MERQA_ADMIN_TLS_CERT_FILE", cert)
	t.Setenv("MERQA_STOREFRONT_HOSTS", "shop.test")
	t.Setenv("MERQA_ROLE", "all")
	if err := healthcheck(t.Context(), []string{"--smoke"}); err != nil {
		t.Fatal(err)
	}
	admin.Close()
	if err := healthcheck(t.Context(), nil); err == nil {
		t.Fatal("missing Admin listener passed health check")
	}
}

// O-3: the liveness check stays healthy while the database is down or another copy holds the lease, so a
// platform that restarts unhealthy containers does not restart a store that cannot help it. --ready, which
// Compose reports, says whether the store can serve: /readyz 200.
func TestHealthcheckReady(t *testing.T) {
	var ready, standby bool
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if standby {
			if r.URL.Path == "/healthz" {
				w.Header().Set(standbyHeader, "1")
			}
			w.WriteHeader(503)
			return
		}
		switch {
		case r.URL.Path == "/healthz":
			w.WriteHeader(204)
		case r.URL.Path == "/readyz" && ready:
			w.WriteHeader(200)
		default:
			w.WriteHeader(503)
		}
	}))
	defer shop.Close()
	t.Setenv("LISTEN_ADDR", shop.Listener.Addr().String())
	t.Setenv("MERQA_ADMIN_LISTEN_ADDR", "")
	t.Setenv("MERQA_ROLE", "all")
	for _, c := range []struct {
		name            string
		ready, standby  bool
		live, readyPass bool
	}{
		{"serving", true, false, true, true},
		{"database down", false, false, true, false},
		{"waiting for the lease", false, true, true, false},
	} {
		ready, standby = c.ready, c.standby
		if err := healthcheck(t.Context(), nil); (err == nil) != c.live {
			t.Errorf("%s: liveness %v", c.name, err)
		}
		if err := healthcheck(t.Context(), []string{"--ready"}); (err == nil) != c.readyPass {
			t.Errorf("%s: readiness %v", c.name, err)
		}
	}
	if err := healthcheck(t.Context(), []string{"--ready", "--smoke"}); err == nil {
		t.Error("accepted two modes")
	}
}
