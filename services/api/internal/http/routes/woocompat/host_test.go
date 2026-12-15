package woocompat

import (
	"net/http/httptest"
	"testing"
)

func TestStorefrontHostDoesNotServeWooCompat(t *testing.T) {
	r := httptest.NewRequest("GET", "https://shop.example/wp-json/wc/v3/orders", nil)
	w := httptest.NewRecorder()
	New("admin.example", nil, nil).ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
