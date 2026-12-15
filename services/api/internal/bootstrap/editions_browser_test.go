package bootstrap

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// Opt-in browser fixture against only the isolated pwbridge test stack. It
// restores the Bridge connection and removes its products/account/store on exit.
func TestEditionsBrowserFixture(t *testing.T) {
	if os.Getenv("PW_EDITIONS_BROWSER_TEST") != "1" {
		t.Skip("manual local browser fixture")
	}
	ctx := context.Background()
	db := pgtest.IsolatedPool(t)
	key, _ := sealedbox.GenerateKey()
	assets := t.TempDir()
	origin, _ := stores.ParseOrigin("http://{handle}.localhost:8086")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development", SetupToken: "edition-fixture-setup", PreviewOrigin: "http://{token}.preview.localhost:8086"}, DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Assets: assetstore.Dir{Root: assets}, SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin}
	m := NewModules(sc)
	user, session, err := signUpVerified(ctx, m, db, "Edition acceptance", uuid.NewString()+"@example.test", "edition fixture password", "edition-fixture-setup")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID) })
	store, err := m.Stores.Create(ctx, user.ID, "Edition acceptance "+uuid.NewString()[:8])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM stores WHERE singleton`) })
	var product string
	if err := db.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status) VALUES('Linen Studio Shirt','linen-studio-shirt','simple','active') RETURNING id::text`).Scan(&product); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `UPDATE stores SET edge_paused=false WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("PW_EDITION_FIXTURE_DIR")
	if dir == "" {
		t.Fatal("PW_EDITION_FIXTURE_DIR required")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	dsn := db.Config().ConnString()
	env := fmt.Sprintf("POSTGRES_DSN=%s\nSEALING_KEY=%s\nASSETS_BASE_URL=http://localhost:8086/assets\nASSETS_DIR=%s\nPREVIEW_DOMAIN=preview.localhost\nADMIN_ORIGIN=http://localhost:5173\nPUBLIC_SCHEME=http\nPORT=8086\nAPP_ENV=development\n", dsn, key.Encode(), assets)
	if err = os.WriteFile(filepath.Join(dir, "storefront.env"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "paths.txt"), []byte(fmt.Sprintf("/store/%s/products/%s\n/store/%s/markets\n%s/fr/\n", store.ID, product, store.ID, store.Domains[0].URL)), 0600); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(router, "development", sc.Logger))
	done := make(chan struct{}, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/edition-fixture/login":
			http.SetCookie(w, &http.Cookie{Name: identity.CookieName, Value: session.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, "/store/"+store.ID.String()+"/products/"+product, 303)
		case "/api/v1/edition-fixture/stop":
			select {
			case done <- struct{}{}:
			default:
			}
			w.WriteHeader(204)
		default:
			router.ServeHTTP(w, r)
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:8085")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	t.Log("Ready: http://localhost:5173/api/v1/edition-fixture/login")
	select {
	case <-done:
	case <-time.After(45 * time.Minute):
	}
}
