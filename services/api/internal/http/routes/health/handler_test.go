package health_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/health"
)

func serve(t *testing.T, ping func(context.Context) error) *httptest.ResponseRecorder {
	t.Helper()
	router := chi.NewRouter()
	api := openapi.NewAPI(router, "development", slog.New(slog.NewTextHandler(io.Discard, nil)))
	health.NewHandler(health.Deps{Ping: ping}).Register(api)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	return recorder
}

func TestHealthReturnsDataEnvelope(t *testing.T) {
	recorder := serve(t, func(context.Context) error { return nil })
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 || body["data"] == nil {
		t.Fatalf("body must be exactly {data}, got %s", recorder.Body)
	}
}

func TestHealthHidesDatabaseErrorBehindErrorEnvelope(t *testing.T) {
	recorder := serve(t, func(context.Context) error { return errors.New("dial tcp 10.0.0.1:5432: secret detail") })
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body)
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Details []any  `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "service_unavailable" || len(body.Error.Details) != 0 {
		t.Fatalf("unexpected error envelope: %s", recorder.Body)
	}
}
