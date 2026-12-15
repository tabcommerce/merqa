package platformhttp

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestRequestLogOmitsQueryString(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&out, nil))
	handler := RequestLog(logger)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	request := httptest.NewRequest(http.MethodGet, "/checkout/?session=secret-cart-token", nil)
	handler.ServeHTTP(httptest.NewRecorder(), request)

	got := out.String()
	if strings.Contains(got, "secret-cart-token") {
		t.Fatalf("query string leaked into log: %s", got)
	}
	if !strings.Contains(got, `"status":418`) {
		t.Fatalf("status missing from log: %s", got)
	}
}

// API3-05: ids in paths (customer ids, order numbers) stay out of logs; the route pattern says
// which endpoint served the request.
func TestRequestLogRecordsRoutePatternNotPath(t *testing.T) {
	var out bytes.Buffer
	router := chi.NewRouter()
	router.Use(RequestLog(slog.New(slog.NewJSONHandler(&out, nil))))
	router.Route("/api/v1", func(r chi.Router) {
		r.Get("/customers/{customer_id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	})

	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/customers/YW5uQGV4YW1wbGUudGVzdA", nil))
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/nowhere/ann@example.test", nil))

	got := out.String()
	if strings.Contains(got, "YW5uQGV4YW1wbGUudGVzdA") || strings.Contains(got, "ann@example.test") {
		t.Fatalf("path ids leaked into log: %s", got)
	}
	if !strings.Contains(got, `"route":"/api/v1/customers/{customer_id}"`) || !strings.Contains(got, `"route":"unmatched"`) {
		t.Fatalf("route patterns missing: %s", got)
	}
}
