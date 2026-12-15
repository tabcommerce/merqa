package storefront

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/fence"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/renderworker"
	"tabcommerce.io/storefront/internal/modules/sites"
)

func TestRenderCapacityReturnsRetryableUnavailable(t *testing.T) {
	h := &Handler{deps: Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://shop.test/search?q=linen", nil)
	h.fail(w, r, fmt.Errorf("render search: %w", renderworker.ErrBusy))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("X-Merqa-Busy") != "render" || w.Header().Get("Retry-After") != "1" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("capacity rejection: status=%d headers=%v", w.Code, w.Header())
	}
}

// A visitor who left before the page was ready is not a failure of the store: no error is logged
// for it. The same error while the visitor still waits is one.
func TestDepartedVisitorIsNotLoggedAsAFailure(t *testing.T) {
	var logs bytes.Buffer
	h := &Handler{deps: Deps{Logger: slog.New(slog.NewTextHandler(&logs, nil))}}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for _, err := range []error{context.Canceled, fmt.Errorf("render page: %w", context.Canceled), fmt.Errorf("%w: %w", fmt.Errorf("store origin"), context.Canceled)} {
		h.fail(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://shop.test/api/v1/status/", nil).WithContext(gone), err)
	}
	if logs.Len() != 0 {
		t.Fatalf("a departed visitor was logged: %s", logs.String())
	}
	w := httptest.NewRecorder()
	h.fail(w, httptest.NewRequest(http.MethodGet, "http://shop.test/", nil), fmt.Errorf("render page: %w", context.Canceled))
	if w.Code != http.StatusInternalServerError || !bytes.Contains(logs.Bytes(), []byte("storefront render failed")) {
		t.Fatalf("a cancellation the visitor did not cause: status %d, logs %q", w.Code, logs.String())
	}
}

func TestLostLeaseReturnsRetryableUnavailable(t *testing.T) {
	ctx := t.Context()
	seed := pgtest.IsolatedPool(t)
	lease := fence.ForRole(seed, time.Minute, "web")
	if err := lease.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	cfg := seed.Config()
	fence.Attach(cfg, lease.Slots(), func(error) {})
	stale, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	if err := lease.Release(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if err := fence.ForRole(seed, time.Minute, "web").Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Deps{Sites: sites.New(sites.Deps{DB: stale}), Logger: slog.New(slog.DiscardHandler)})
	w := httptest.NewRecorder()
	h.PasswordGate(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://shop.test/", nil))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("lost lease: status=%d headers=%v", w.Code, w.Header())
	}
}
