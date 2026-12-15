package paymentledger_test

import (
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/bootstrap"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/modules/accounts"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/api/internal/svc"
	"tabcommerce.io/platform/pgtest"
)

func TestReconciliationEndpointsRequireOwner(t *testing.T) {
	f := setupReceipt(t)
	for _, tc := range []struct {
		method, path string
		status       int
	}{{"GET", "/findings", 200}, {"POST", "/runs", 204}, {"POST", "/findings/1/acknowledge", 404}} {
		for _, role := range []string{"staff", "owner"} {
			req := httptest.NewRequest(tc.method, "/api/v1/payment-reconciliation"+tc.path, nil)
			access := f.access
			access.Role = role
			req = req.WithContext(identity.WithAccess(req.Context(), access))
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, req)
			want := tc.status
			if role == "staff" {
				want = 403
			}
			if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("%s %s got %d %v %s", role, tc.path, w.Code, w.Header(), w.Body.String())
			}
		}
	}
}

// The owner's "run now" reaches the payment process at once; a refused request reaches nothing.
func TestRequestedReconciliationWakesPaymentProcess(t *testing.T) {
	var wakes atomic.Int64
	process := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == ledger.AdminWakePath && r.ContentLength == 0 {
			wakes.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer process.Close()
	client, err := ledger.NewAdminClient(process.Listener.Addr().String(), base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	db := pgtest.Pool(t)
	r := chi.NewRouter()
	sc := &svc.ServiceContext{DB: db, Logger: slog.New(slog.DiscardHandler), Now: time.Now, Config: svc.Config{PaymentRefunds: client, PreviewOrigin: "https://{token}.preview.test"}}
	bootstrap.NewRegistry(sc, bootstrap.NewModules(sc)).Register(openapi.NewAPI(r, "development", sc.Logger))
	access := accounts.Access{StoreID: pgtest.Store(t, db), UserID: uuid.New(), Role: "staff"}
	for _, tc := range []struct {
		role        string
		status      int
		wakesBefore int64
	}{{"staff", 403, 0}, {"owner", 204, 0}, {"owner", 204, 1}} {
		if wakes.Load() != tc.wakesBefore {
			t.Fatalf("%d wakes before %s request", wakes.Load(), tc.role)
		}
		req := httptest.NewRequest("POST", "/api/v1/payment-reconciliation/runs", nil)
		access.Role = tc.role
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(identity.WithAccess(req.Context(), access)))
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.role, w.Code, w.Body.String())
		}
	}
	if wakes.Load() != 2 {
		t.Fatalf("%d wakes", wakes.Load())
	}
}
