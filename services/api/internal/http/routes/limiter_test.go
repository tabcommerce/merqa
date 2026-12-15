package routes_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes"
	"tabcommerce.io/api/internal/http/routes/account"
	"tabcommerce.io/api/internal/http/routes/developer"
)

func TestAccountAndDeviceLimitsAdmitFreshSources(t *testing.T) {
	t.Run("account mail", func(t *testing.T) {
		checkFreshSource(t, account.NewHandler(nil, false), "/api/v1/account/recover", 20)
	})
	t.Run("device start", func(t *testing.T) {
		checkFreshSource(t, developer.NewHandler(nil, nil, nil), "/api/v1/developer/authorization", 10)
	})
}

// An empty object reaches input validation after the per-source limiter.
// This exercises the actual route without sending mail or creating devices.
func checkFreshSource(t *testing.T, handler routes.Extension, path string, limit int) {
	t.Helper()
	r := chi.NewRouter()
	handler.Register(openapi.NewAPI(r, "development", slog.New(slog.DiscardHandler)))
	request := func(peer string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = peer
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	for i := range 4097 {
		// Each address has its own /64 rate-limit key.
		if got := request(fmt.Sprintf("[2001:db8:%x::1]:80", i)); i < 4096 && got != http.StatusUnprocessableEntity {
			t.Fatalf("source %d while filling the table: got %d, want 422", i, got)
		}
	}
	for i := range limit {
		if got := request("192.0.2.1:80"); got != http.StatusUnprocessableEntity {
			t.Fatalf("fresh source request %d after distinct-source flood: got %d, want 422", i+1, got)
		}
	}
	if got := request("192.0.2.1:80"); got != http.StatusTooManyRequests {
		t.Fatalf("request past per-source quota: got %d, want 429", got)
	}
}
