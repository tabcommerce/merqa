package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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

func checkInstanceWiring(t *testing.T, full bool) {
	t.Helper()
	key, _ := sealedbox.GenerateKey()
	origin, _ := stores.ParseOrigin("https://{handle}.test")
	sc := &svc.ServiceContext{Assets: assetstore.Dir{Root: t.TempDir()}, SealingKey: key, StorefrontPublicKey: key.Public(), StorefrontOrigin: origin, Logger: slog.Default(), DB: pgtest.IsolatedPool(t), Now: time.Now, Config: svc.Config{SetupToken: "secret", PreviewOrigin: "https://{token}.preview.test"}}
	m := NewModules(sc)
	ctx := context.Background()
	info, err := m.Accounts.Instance(ctx)
	want := "setup"
	if full {
		want = "open"
	}
	if err != nil || info.Registration != want || info.MultiStore != full {
		t.Fatalf("before: %+v %v", info, err)
	}
	_, session, err := signUpVerified(ctx, m, sc.DB, "Owner", "owner@example.test", "long password", "secret")
	if err != nil {
		t.Fatal(err)
	}
	info, err = m.Accounts.Instance(ctx)
	want = "closed"
	if full {
		want = "open"
	}
	if err != nil || info.Registration != want || info.MultiStore != full {
		t.Fatalf("after: %+v %v", info, err)
	}
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))
	cookie := &http.Cookie{Name: identity.CookieName, Value: session.Token}
	t.Run("update account before creating a store", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/account", strings.NewReader(`{"locale":"de"}`))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"locale":"de"`) {
			t.Fatalf("update account: %d %s", w.Code, w.Body)
		}
	})
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/stores", strings.NewReader(`{"name":"Edition store","site_url":"https://woo.example"}`))
		req.AddCookie(cookie)
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		code := 201
		if i == 1 && !full {
			code = 403
		}
		if w.Code != code || (code == 403 && !strings.Contains(w.Body.String(), "store_limit")) {
			t.Fatalf("create: %d %s", w.Code, w.Body.String())
		}
	}
}
