package bootstrap

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/themeproto/client"
)

// This local-only fixture uses a disposable schema and synthetic identities.
// It uses a synthetic HTTP Bridge and can export private config for a separate
// actual Storefront binary. No external Woo or production account is present.
func TestDeveloperBrowserFixture(t *testing.T) {
	if os.Getenv("PW_DEVELOPER_BROWSER_TEST") != "1" {
		t.Skip("manual local device authorization fixture")
	}
	ctx := context.Background()
	if binary := os.Getenv("PW_DEVELOPER_CLI_BINARY"); binary != "" {
		pool, e := renderworker.New(renderworker.Config{Program: filepath.Join(filepath.Dir(binary), "merqa-render"), Args: []string{renderworker.Flag}})
		if e != nil {
			t.Fatal(e)
		}
		ctx = client.WithExecutor(ctx, pool.Run)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	assets := t.TempDir()
	origin, err := stores.ParseOrigin("http://{handle}.localhost:8098")
	if err != nil {
		t.Fatal(err)
	}
	db := pgtest.IsolatedPool(t)
	var offset atomic.Int64
	sc := &svc.ServiceContext{DB: db, Assets: assetstore.Dir{Root: assets}, SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin, Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }, Logger: slog.Default(), Config: svc.Config{SetupToken: "fixture", ThemeDevelopmentEnabled: true, PreviewOrigin: "http://{token}.preview.localhost:8098"}}
	m := NewModules(sc)
	user, session, err := signUpVerified(ctx, m, db, "Developer test", "developer@fixture.example.test", "local-fixture-password", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	store := pgtest.Store(t, db)
	if _, err = db.Exec(ctx, `UPDATE stores SET name='Local CLI test store' WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
		t.Fatal(err)
	}

	if _, err = db.Exec(ctx, `INSERT INTO domains(host,kind) VALUES('cli-fixture.localhost','platform')`); err != nil {
		t.Fatal(err)
	}
	main, err := m.Themes.InstallStarter(ctx, store, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Themes.Copy(ctx, store, main.ID, "Manual draft"); err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("PW_DEVELOPER_STOREFRONT_CONFIG"); path != "" {
		dsn := db.Config().ConnString()
		config := map[string]string{"APP_ENV": "development", "PORT": "8098", "POSTGRES_DSN": dsn, "SEALING_KEY": key.Encode(), "ASSETS_DIR": assets, "ASSETS_BASE_URL": "http://127.0.0.1:8098/assets", "PREVIEW_DOMAIN": "preview.localhost", "ADMIN_ORIGIN": "http://localhost:5187", "PUBLIC_SCHEME": "http", "RENDER_WORKER_ISOLATION": "process"}
		body, e := json.Marshal(config)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(path, body, 0600); e != nil {
			t.Fatal(e)
		}
		defer os.Remove(path)
	}
	t.Logf("Fixture store %s; main theme %s", store, main.ID)
	r := chi.NewRouter()
	r.Use(http.NewCrossOriginProtection().Handler)
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))
	r.Get("/api/v1/developer-fixture/login", func(w http.ResponseWriter, r *http.Request) {
		cookie := identity.SessionCookie(session.Token, session.ExpiresAt, false)
		http.SetCookie(w, &cookie)
		http.Redirect(w, r, "/developer/authorize", 303)
	})
	r.Post("/api/v1/developer-fixture/expire", func(w http.ResponseWriter, r *http.Request) {
		offset.Store(int64(11 * time.Minute))
		w.WriteHeader(204)
	})
	r.Post("/api/v1/developer-fixture/reset-clock", func(w http.ResponseWriter, r *http.Request) { offset.Store(0); w.WriteHeader(204) })
	done := make(chan struct{}, 1)
	r.Post("/api/v1/developer-fixture/stop", func(w http.ResponseWriter, r *http.Request) {
		select {
		case done <- struct{}{}:
		default:
		}
		w.WriteHeader(204)
	})
	l, err := net.Listen("tcp4", "127.0.0.1:8097")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: r, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	defer server.Close()
	go server.Serve(l)
	t.Log("Ready: local API 8097; open /api/v1/developer-fixture/login through the Admin Vite proxy")
	select {
	case <-done:
	case <-time.After(45 * time.Minute):
	}
}
