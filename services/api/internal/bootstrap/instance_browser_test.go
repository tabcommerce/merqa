package bootstrap

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// Explicit local acceptance fixture: fresh schema, no merchant connection.
// All data is dropped on fixture shutdown.
func TestInstanceBrowserFixture(t *testing.T) {
	if os.Getenv("PW_INSTANCE_BROWSER_TEST") != "1" {
		t.Skip("manual local browser fixture")
	}
	key, _ := sealedbox.GenerateKey()
	origin, _ := stores.ParseOrigin("http://{handle}.localhost:8086")
	sc := &svc.ServiceContext{DB: pgtest.IsolatedPool(t), Now: time.Now, Config: svc.Config{Environment: "development", SetupToken: "e3-setup-token", PreviewOrigin: "http://{token}.preview.localhost:8086"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Assets: assetstore.Dir{Root: t.TempDir()}, SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin}
	m := NewModules(sc)
	router := chi.NewRouter()
	router.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(router, "development", sc.Logger))
	done := make(chan struct{}, 1)
	router.Get("/api/v1/instance-fixture/stop", func(w http.ResponseWriter, r *http.Request) {
		select {
		case done <- struct{}{}:
		default:
		}
		w.WriteHeader(204)
	})
	listener, err := net.Listen("tcp", "127.0.0.1:8087")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: router, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	t.Log("Ready: http://localhost:5173/sign-up (test token e3-setup-token)")
	select {
	case <-done:
	case <-time.After(45 * time.Minute):
	}
}
