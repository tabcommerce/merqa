package paymentledger

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	ledger "tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/pgtest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
)

func TestEnrollmentRequiresOwnerAndVerifiedSource(t *testing.T) {
	r := chi.NewRouter()
	store, user := uuid.New(), uuid.New()
	calls := 0
	r.Use(identity.Middleware(func(_ context.Context, token string, _ uuid.UUID) (accounts.Access, error) {
		return accounts.Access{StoreID: store, UserID: user, Role: token}, nil
	}, false))
	RegisterEnrollment(humachi.New(r, huma.DefaultConfig("Test", "1")), nil, func(_ context.Context, id uuid.UUID) (string, string, error) {
		calls++
		if id != store {
			t.Fatal("foreign store resolved")
		}
		return strings.Repeat("a", 64), "shop.example", nil
	})
	request := func(action, role, extra string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/payment-enrollments/stripe/test/"+action, strings.NewReader(`{"account":"acct_test","request_id":"`+uuid.NewString()+`"`+extra+`}`))
		req.Header.Set("Content-Type", "application/json")
		if role != "" {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: role})
		}
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	request("start", "", "", 401)
	request("start", "staff", "", 403)
	request("start", "owner", `,"source":"forged"`, 422)
	request("start", "owner", `,"credential":"not-accepted"`, 422)
	for _, op := range []string{"activate", "disable"} {
		request(op, "staff", `,"source":"`+strings.Repeat("a", 64)+`"`, 403)
	}
	request("activate", "owner", `,"source":"`+strings.Repeat("b", 64)+`"`, 403)
	if calls != 1 {
		t.Fatal("untrusted owner or body resolved a connection")
	}
	request("start", "owner", "", 503)
	if calls != 2 {
		t.Fatal("owner did not reach source resolver")
	}
}

func TestPayPalRequiresSealedProof(t *testing.T) {
	sealed := strings.Repeat("AAAA", 20)
	if _, ok := enrollmentProof("paypal", EnrollmentFinish{Sealed: sealed}); !ok {
		t.Fatal("valid sealed proof rejected")
	}
	if _, ok := enrollmentProof("paypal", EnrollmentFinish{Code: "partner", Sealed: sealed}); ok {
		t.Fatal("accepted mixed proof")
	}
}

func TestOwnerListsGrantFromFreshSession(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	_, err := db.Exec(t.Context(), "INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES('stripe','test',57,$1,'acct_test',$2)", strings.Repeat("a", 64), []byte("private-credential"))
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(identity.Middleware(func(_ context.Context, token string, _ uuid.UUID) (accounts.Access, error) {
		return accounts.Access{StoreID: store, UserID: uuid.New(), Role: token}, nil
	}, false))
	RegisterEnrollmentList(humachi.New(r, huma.DefaultConfig("Test", "1")), ledger.ReceiptReader{DB: db})
	for _, tc := range []struct {
		role string
		code int
	}{{"", 401}, {"staff", 403}, {"owner", 200}} {
		req := httptest.NewRequest("GET", "/api/v1/payment-enrollments", nil)
		if tc.role != "" {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: tc.role})
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatal(tc.role, w.Code, w.Body.String())
		}
		if tc.role == "owner" && (!strings.Contains(w.Body.String(), `"generation":"57"`) || !strings.Contains(w.Body.String(), `"state":"active"`) || strings.Contains(w.Body.String(), "sealed") || w.Header().Get("Cache-Control") != "private, no-store") {
			t.Fatal(w.Body.String(), w.Header())
		}
	}
}
