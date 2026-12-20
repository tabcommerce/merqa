package cart

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	cartmodule "tabcommerce.io/storefront/internal/modules/cart"
)

func TestPurchaseAccess(t *testing.T) {
	r := chi.NewRouter()
	svc := cartmodule.New(cartmodule.Deps{Host: func(context.Context, string) (uuid.UUID, error) { return uuid.Nil, nil }})
	Register(r, svc, slog.Default(), true, "", false)
	const path = apiPrefix + "account/purchase-contracts"
	const checkout = `{"plan_id":"11111111-1111-1111-1111-111111111111","quantity":1,"address":{},"contact_email":"ada@example.test","timezone":"UTC","quote_digest":"0000000000000000000000000000000000000000000000000000000000000000","accept_recurring":true,"idempotency_key":"11111111-1111-1111-1111-111111111111","payment_method":"pm_test"}`
	for _, c := range []struct {
		method, path, origin, body string
		code                       int
	}{
		{"GET", path, "", "", 401},
		{"POST", path + "/11111111-1111-1111-1111-111111111111/retry", "https://shop.test", `{"payment_method":"pm_new","version":2,"accept_recurring":true,"confirm_payment":true,"order_number":"1001","currency":"USD","expected_total":1090}`, 401},
		{"POST", path + "/11111111-1111-1111-1111-111111111111/retry", "https://other.test", "{}", 403},
		{"POST", path + "/checkout", "https://shop.test", `{"plan_id":"11111111-1111-1111-1111-111111111111","quantity":1,"address":{},"timezone":"UTC","quote_digest":"0000000000000000000000000000000000000000000000000000000000000000","accept_recurring":true,"idempotency_key":"11111111-1111-1111-1111-111111111111","payment_method":"pm_test"}`, 422},
		{"POST", path + "/checkout", "https://shop.test", checkout, 401},
		{"POST", path + "/checkout", "https://shop.test", strings.Replace(checkout, `"address":{}`, `"address":{},"customer_note":"`+strings.Repeat("📦", 2000)+`"`, 1), 401},
		{"POST", path + "/11111111-1111-1111-1111-111111111111/card", "https://shop.test", `{"payment_method":"pm_test","accept_recurring":true,"version":1}`, 401},
		{"POST", path + "/11111111-1111-1111-1111-111111111111/payment", "https://shop.test", `{"order_number":"1001"}`, 401},
		{"POST", path + "/11111111-1111-1111-1111-111111111111/actions", "https://shop.test", `{"action":"cancel","version":1}`, 401},
		{"POST", path + "/11111111-1111-1111-1111-111111111111/quote", "https://shop.test", `{"version":1,"date":"2027-01-01"}`, 401},
		{"POST", path + "/quote", "https://other.test", "{}", 403},
		{"POST", path + "/checkout", "https://other.test", "{}", 403},
		{"POST", path + "/11111111-1111-1111-1111-111111111111/actions", "https://other.test", "{}", 403},
		{"POST", path + "/quote", "https://shop.test", `{"plan_id":"11111111-1111-1111-1111-111111111111","quantity":1,"address":{},"timezone":"UTC"}`, 401},
	} {
		req := httptest.NewRequest(c.method, "https://shop.test"+c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", c.origin)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != c.code || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Errorf("%s got %d %s", c.path, w.Code, w.Body.String())
		}
	}
	if !PaymentStart(path+"/checkout") || !PaymentStart(path+"/abc/card") || !PaymentStart(path+"/abc/payment") || !PaymentStart(path+"/abc/retry") || !OrderCall(path+"/abc/retry") || PaymentStart(path+"/abc/actions") || !OrderCall(path+"/checkout") || !PreparationPath(path+"/quote") {
		t.Error("wrong payment route policy")
	}
}
