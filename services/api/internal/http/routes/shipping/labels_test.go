package shipping

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	module "tabcommerce.io/api/internal/modules/shipping"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestShippingLabelRoutesReadNativeConnections(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	keys, _ := sealedbox.GenerateKey()
	s := module.NewLabelService(db, keys)
	router := chi.NewRouter()
	NewHandler(nil).WithLabels(s).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	path := "/api/v1/shipping/providers"
	if w := request(router, uuid.Nil, "GET", path, ""); w.Code != 401 {
		t.Fatalf("anonymous %d", w.Code)
	}
	if w := request(router, store, "GET", path, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"provider":"shippo"`) || strings.Contains(w.Body.String(), "sendcloud") {
		t.Fatalf("connections %d %s", w.Code, w.Body)
	}
	if w := request(router, store, "GET", "/api/v1/orders/123/shipping-labels", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"labels":[]`) {
		t.Fatalf("empty labels %d %s", w.Code, w.Body)
	}
	if w := request(router, store, "PUT", path+"/shippo", `{"credentials":{"api_key":"bad"}}`); w.Code != 422 || !strings.Contains(w.Body.String(), "invalid_api_key") {
		t.Fatalf("invalid key %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", path + "/sendcloud", `{"credentials":{"api_key":"disabled"}}`},
		{"POST", "/api/v1/orders/123/shipping-labels/rates", `{"provider":"sendcloud","fulfillment_id":null,"parcel":{"weight_grams":1,"length_mm":1,"width_mm":1,"height_mm":1}}`},
	} {
		if w := request(router, store, tc.method, tc.path, tc.body); w.Code != 422 {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/shipping-labels/1/document", nil))
	if w.Code != 401 {
		t.Fatalf("document anonymous %d", w.Code)
	}
}
