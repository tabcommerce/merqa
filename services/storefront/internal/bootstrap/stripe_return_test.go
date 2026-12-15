package bootstrap

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"tabcommerce.io/storefront/internal/svc"
)

func TestLockedStoreCleansStripeReturnBeforePasswordPage(t *testing.T) {
	t.Setenv("EDGE_ORIGIN_SECRET", "")
	t.Setenv("REGIONAL_RUNTIME_URL", "")
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), "UPDATE stores SET password_enabled=true,password='fixture' WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), "INSERT INTO domains(host,kind,is_primary) VALUES ('locked-pay.example','platform',true)"); err != nil {
		t.Fatal(err)
	}
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sc := &svc.ServiceContext{Config: svc.Config{Environment: "development"}, DB: db, SealingKey: key, Now: time.Now,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	router := NewRouter(sc, NewModules(sc))
	for _, route := range []string{"/checkout", "/checkouts/pay?key=wc_order_fixture"} {
		link := route
		if strings.Contains(link, "?") {
			link += "&"
		} else {
			link += "?"
		}
		link += "merqa_stripe_return=1&payment_intent=pi_fixture&payment_intent_client_secret=fixture_secret"
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://locked-pay.example"+link, nil))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != route ||
			w.Header().Get("Referrer-Policy") != "no-referrer" || strings.Contains(w.Body.String(), "fixture_secret") {
			t.Fatalf("locked return was not cleaned before password admission: status=%d location=%q", w.Code, w.Header().Get("Location"))
		}
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://locked-pay.example"+route, nil))
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "Opening soon") {
			t.Fatalf("clean return bypassed the password page: status=%d", w.Code)
		}
	}
}
