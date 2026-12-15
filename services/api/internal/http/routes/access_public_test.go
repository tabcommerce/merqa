package routes_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
)

func TestPublicOperationsReachTheirOwnAuthentication(t *testing.T) {
	sc := &svc.ServiceContext{DB: pgtest.Pool(t), Now: time.Now, Logger: slog.New(slog.DiscardHandler), Config: svc.Config{PreviewOrigin: "https://{token}.preview.test"}}
	m := bootstrap.NewModules(sc)
	r := chi.NewRouter()
	r.Use(identity.Middleware(m.Accounts.Resolve, false))
	bootstrap.NewRegistry(sc, m).Register(openapi.NewAPI(r, "development", sc.Logger))

	for _, tc := range []struct {
		method, path, body string
		status             int
		message, location  string
	}{
		{http.MethodGet, "/api/v1/developer/themes", "", 401, "device_unauthorized", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.message) || w.Header().Get("Location") != tc.location {
				t.Errorf("response %d, Location %q, body %s", w.Code, w.Header().Get("Location"), w.Body)
			}
		})
	}
}
