package bootstrap

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"tabcommerce.io/jobs/internal/svc"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/sealedbox"
)

// The delivery client the process really builds: outside development it refuses anything that is not a
// public HTTPS endpoint, and it never follows a redirect in any environment (a signed request must not
// be replayed to an address its owner did not enter).
func TestApplicationDeliveryClientIsThePublicOne(t *testing.T) {
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
		}
	}))
	defer local.Close()
	for _, env := range []string{"production", "test"} {
		d := appDelivery(&svc.ServiceContext{Config: svc.Config{Environment: env}, SealingKey: key})
		if d == nil || d.AllowLoopback {
			t.Fatalf("%s: loopback allowed or no delivery: %+v", env, d)
		}
		if d.HTTP.CheckRedirect == nil || !errors.Is(d.HTTP.CheckRedirect(nil, nil), http.ErrUseLastResponse) {
			t.Fatalf("%s: redirects are followed", env)
		}
		for _, raw := range []string{local.URL + "/hooks", "https://127.0.0.1/hooks", "https://169.254.169.254/latest/meta-data/", "https://[fd00:ec2::254]/", "https://localhost/hooks"} {
			if _, err := d.HTTP.Post(raw, "application/json", nil); !errors.Is(err, publichttp.ErrUnsafe) {
				t.Errorf("%s: %s: %v", env, raw, err)
			}
		}
	}
	if hits != 0 {
		t.Fatalf("%d requests reached a local listener", hits)
	}
	dev := appDelivery(&svc.ServiceContext{Config: svc.Config{Environment: "development"}, SealingKey: key})
	if _, err := dev.HTTP.Post("https://127.0.0.1/hooks", "application/json", nil); !errors.Is(err, publichttp.ErrUnsafe) {
		t.Fatalf("development HTTPS bypassed public egress: %v", err)
	}
	if !dev.AllowLoopback {
		t.Fatal("development does not allow loopback")
	}
	r, err := dev.HTTP.Post(local.URL+"/redirect", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusTemporaryRedirect || hits != 1 {
		t.Fatalf("development followed a redirect: status %d, %d requests", r.StatusCode, hits)
	}
}
