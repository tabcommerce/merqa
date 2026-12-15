package operator

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/fonts"
	"tabcommerce.io/platform/pgtest"
)

func TestInstanceFontRoutes(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	h := Handler{DB: db, Token: strings.Repeat("x", 32), Fonts: fonts.New(fonts.Deps{DB: db})}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := h.Router(openapi.NewConfig("production", logger))
	for _, tc := range []struct {
		method, path, token, body string
		want                      int
	}{
		{http.MethodGet, "/fonts", "", "", http.StatusUnauthorized},
		{http.MethodGet, "/fonts", h.Token, "", http.StatusOK},
		{http.MethodPost, "/fonts/test/status", h.Token, `{"status":"retired"}`, http.StatusUnprocessableEntity},
		{http.MethodPost, "/fonts/import", "wrong", `{"id":"test"}`, http.StatusUnauthorized},
		{http.MethodPost, "/themes", h.Token, "{}", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, Prefix+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d want %d: %s", tc.method, tc.path, w.Code, tc.want, w.Body.String())
		}
	}
}
