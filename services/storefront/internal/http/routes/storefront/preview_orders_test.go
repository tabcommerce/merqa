package storefront

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	platformhttp "tabcommerce.io/platform/http"
)

// Theme editor previews shop the store's real cart but never place or pay an
// order (checkout-takeover.md): a theme's own checkout script runs there too.
func TestPreviewHostsNeverPlaceOrders(t *testing.T) {
	reached := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached++; w.WriteHeader(http.StatusOK) })
	handler := PreviewOrders("preview.merqa.test")(next)
	for _, tc := range []struct {
		method, host, path string
		refused            bool
	}{
		{"POST", "tok123.preview.merqa.test", "/api/storefront/v1/checkout", true},
		{"POST", "tok123.preview.merqa.test", "/api/storefront/v1/checkout?market=eu", true},
		{"POST", "tok123.preview.merqa.test:8443", "/api/storefront/v1/checkout/payment", true},
		{"POST", "TOK123.Preview.Merqa.Test", "/api/storefront/v1/orders/41/pay", true},
		{"POST", "TOK123.Preview.Merqa.Test", "/api/storefront/v1/cart/recover", true},
		{"POST", "tok123.preview.merqa.test", "/api/storefront/v1/orders/41/pay/complete", true},
		// Reading and recalculating stay open in previews: the theme draws its page from them.
		{"GET", "tok123.preview.merqa.test", "/api/storefront/v1/checkout", false},
		{"PUT", "tok123.preview.merqa.test", "/api/storefront/v1/checkout/customer", false},
		{"POST", "tok123.preview.merqa.test", "/api/storefront/v1/cart/items", false},
		{"GET", "tok123.preview.merqa.test", "/api/storefront/v1/checkout/status", false},
		// The store's own host places orders as before.
		{"POST", "shop.example.com", "/api/storefront/v1/checkout", false},
		{"POST", "preview.merqa.test", "/api/storefront/v1/checkout", false},
		{"POST", "evil-preview.merqa.test", "/api/storefront/v1/checkout", false},
	} {
		reached = 0
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if tc.refused {
			var body struct {
				Error struct{ Code string } `json:"error"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if w.Code != http.StatusForbidden || body.Error.Code != "preview_read_only" || w.Header().Get("Referrer-Policy") != "no-referrer" || reached != 0 || w.Header().Get("Cache-Control") != "private, no-store" {
				t.Errorf("%s %s%s: %d %s reached=%d", tc.method, tc.host, tc.path, w.Code, w.Body, reached)
			}
		} else if reached != 1 {
			t.Errorf("%s %s%s: refused", tc.method, tc.host, tc.path)
		}
	}
	// Without a preview domain nothing is refused.
	reached = 0
	r := httptest.NewRequest("POST", "/api/storefront/v1/checkout", nil)
	r.Host = "tok.preview.merqa.test"
	PreviewOrders("")(next).ServeHTTP(httptest.NewRecorder(), r)
	if reached != 1 {
		t.Fatal("no preview domain: every host is a store")
	}
}

func TestFixedPreviewOrders(t *testing.T) {
	for _, token := range []string{"", "valid"} {
		for _, path := range []string{"checkout", "checkout/payment", "checkout/payment/resume", "orders/41/pay", "orders/pay/complete", "cart/recover"} {
			r := httptest.NewRequest("POST", "https://shop.test:9443/api/storefront/v1/"+path, nil)
			w := httptest.NewRecorder()
			PreviewOrders("")(http.NotFoundHandler()).ServeHTTP(w, r.WithContext(platformhttp.WithFixedPreview(r.Context(), token)))
			if w.Code != 403 || !strings.Contains(w.Body.String(), "preview_read_only") {
				t.Errorf("%s %d", path, w.Code)
			}
		}
	}
}
