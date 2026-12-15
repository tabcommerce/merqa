package products

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/orders"
	"tabcommerce.io/api/internal/modules/accounts"
)

// reaches reports whether a request passes validation into its handler.
// The handlers have no services, so reaching one panics.
func reaches(t *testing.T, router *chi.Mux, method, path, body string) (reached bool, code int) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), uuid.New()))
	rec := httptest.NewRecorder()
	defer func() {
		if recover() != nil {
			reached = true
		}
	}()
	router.ServeHTTP(rec, req)
	return false, rec.Code
}

func TestWritesNeedNoVersion(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).Register(api)
	orders.NewHandler(nil).Register(api)

	for _, tc := range []struct{ method, path, body string }{
		{"PATCH", "/api/v1/products/7", `{"product":{"name":"Mug"}}`},
		{"DELETE", "/api/v1/products/7", ``},
		{"PATCH", "/api/v1/products/7/variations", `{"variations":[{"id":70,"regular_price":"9"}]}`},
		{"POST", "/api/v1/products/7/inventory", `{"variation_id":70,"expected_quantity":3,"quantity":5}`},
		{"POST", "/api/v1/orders/9/status", `{"status":"completed"}`},
		{"PATCH", "/api/v1/orders/9/customer-note", `{"text":"Ring once"}`},
		{"POST", "/api/v1/orders/9/shipments", `{"items":[{"line_item_id":1,"quantity":1}],"carrier":"UPS","tracking_number":"1Z","tracking_url":"","notify_customer":false}`},
		{"PUT", "/api/v1/orders/9/shipments/5", `{"items":[{"line_item_id":1,"quantity":1}],"carrier":"","tracking_number":"","tracking_url":"","notify_customer":false}`},
		{"DELETE", "/api/v1/orders/9/shipments/5", ``},
	} {
		if reached, code := reaches(t, router, tc.method, tc.path, tc.body); !reached {
			t.Errorf("%s %s without a version: %d", tc.method, tc.path, code)
		}
	}
	// Stock moves only through the inventory route.
	for _, tc := range []struct{ method, path, body string }{
		{"PATCH", "/api/v1/products/7/variations", `{"variations":[{"id":70,"stock_quantity":5}]}`},
		{"PATCH", "/api/v1/products/7", `{"expected_modified":"2026-10-17T04:00:00","product":{"name":"Mug"}}`},
		{"POST", "/api/v1/products/7/inventory", `{"quantity":5}`},
	} {
		if reached, code := reaches(t, router, tc.method, tc.path, tc.body); reached || code != 422 {
			t.Errorf("%s %s %s: reached=%v %d", tc.method, tc.path, tc.body, reached, code)
		}
	}
}

func TestOrganizationWritesRequireCompleteIntent(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).Register(api)
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/api/v1/products/7/collections/5", `{"included":true}`},
		{"PUT", "/api/v1/products/7/collections/5", `{"expected_version":"revision"}`},
		{"PUT", "/api/v1/products/7/collections/5", `{"expected_version":"","included":false}`},
		{"PATCH", "/api/v1/products/7", `{"product":{"publication":{"status":"active"}}}`},
		{"PATCH", "/api/v1/products/7", `{"product":{"publication":{"status":"publish","online_store":true}}}`},
	} {
		if reached, code := reaches(t, router, tc.method, tc.path, tc.body); reached || code != 422 {
			t.Errorf("%s %s %s: reached=%v %d", tc.method, tc.path, tc.body, reached, code)
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/api/v1/products/7/collections/5", `{"expected_version":"revision","included":false}`},
		{"PATCH", "/api/v1/products/7", `{"product":{"publication":{"status":"active","online_store":false}}}`},
	} {
		if reached, code := reaches(t, router, tc.method, tc.path, tc.body); !reached {
			t.Errorf("valid intent rejected: %s %s: %d", tc.method, tc.path, code)
		}
	}
}

// A Theme template is a template suffix: the names the theme editor creates.
func TestThemeTemplateSuffixIsValidated(t *testing.T) {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(nil).Register(api)
	for _, suffix := range []string{"../page", "Gift", "a.b", "a b", strings.Repeat("x", 101)} {
		if reached, code := reaches(t, router, "PATCH", "/api/v1/products/7", `{"product":{"template_suffix":"`+suffix+`"}}`); reached || code != 422 {
			t.Errorf("template suffix %q: reached=%v %d", suffix, reached, code)
		}
	}
	for _, suffix := range []string{"", "gift", "gift-wrap_2", strings.Repeat("x", 100)} {
		if reached, code := reaches(t, router, "PATCH", "/api/v1/products/7", `{"product":{"template_suffix":"`+suffix+`"}}`); !reached {
			t.Errorf("template suffix %q rejected: %d", suffix, code)
		}
	}
}

// Deleting variations needs products.delete; editing them needs products.write.
func TestVariationDeletesNeedDeletePermission(t *testing.T) {
	router := chi.NewRouter()
	NewHandler(nil).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	send := func(permissions []string, body string) (reached bool, code int) {
		req := httptest.NewRequest("PATCH", "/api/v1/products/7/variations", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(identity.WithAccess(req.Context(), accounts.Access{UserID: uuid.New(), StoreID: uuid.New(), Role: "staff", Permissions: permissions}))
		rec := httptest.NewRecorder()
		defer func() {
			if recover() != nil {
				reached = true
			}
		}()
		router.ServeHTTP(rec, req)
		return false, rec.Code
	}
	if reached, code := send([]string{"products.write"}, `{"delete":[70]}`); reached || code != 403 {
		t.Fatalf("delete without products.delete: reached=%v %d", reached, code)
	}
	if reached, _ := send([]string{"products.write"}, `{"variations":[{"id":70,"regular_price":"9"}]}`); !reached {
		t.Fatal("edit refused")
	}
	if reached, code := send([]string{"products.write"}, `{"create":{"selected_options":[{"name":"Size","value":"S"}],"regular_price":"9","sku":"SMALL"}}`); !reached {
		t.Fatalf("variant create refused: %d", code)
	}
	if reached, _ := send([]string{"products.write", "products.delete"}, `{"delete":[70]}`); !reached {
		t.Fatal("delete with products.delete refused")
	}
}

func TestCreateAcceptsVariantRows(t *testing.T) {
	router := chi.NewRouter()
	NewHandler(nil).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	body := `{"name":"Mug","type":"variable","idempotency_key":"product-create-key123","options":[{"name":"Size","values":[{"name":"S"}]}],"variations":[{"selected_options":[{"name":"Size","value":"S"}],"regular_price":"12","sale_price":"10","stock_quantity":0,"image_id":4,"sku":"small"}]}`
	if ok, code := reaches(t, router, "POST", "/api/v1/products", body); !ok {
		t.Fatalf("row rejected: %d", code)
	}
}
