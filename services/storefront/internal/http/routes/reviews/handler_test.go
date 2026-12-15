package reviews

import (
	"context"
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/reviews"
)

func TestReviewWritesRequireSameOrigin(t *testing.T) {
	r := chi.NewRouter()
	Register(r, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	for _, origin := range []string{"", "https://evil.test"} {
		req := httptest.NewRequest("POST", "http://shop.test/api/storefront/v1/reviews/submit", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("origin %q got %d", origin, w.Code)
		}
	}
}

func TestReviewMediaPolicyFollowsTransportSecurity(t *testing.T) {
	for _, secure := range []bool{false, true} {
		r := chi.NewRouter()
		Register(r, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), secure)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/reviews/", nil))
		policy := w.Header().Get("Content-Security-Policy")
		if strings.Contains(policy, " http:") == secure {
			t.Fatalf("secure=%v media policy=%s", secure, policy)
		}
		if !strings.Contains(policy, "frame-ancestors 'none'") {
			t.Fatal("composer can be framed")
		}
	}
}

func TestReviewComposerUsesStoreBrandShell(t *testing.T) {
	r := chi.NewRouter()
	RegisterWithShell(r, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), true, "", func(*http.Request) *pages.BrandShell {
		return &pages.BrandShell{
			ShopName: "Atelier Roasters",
			Locale:   "fr-FR",
			Dir:      "ltr",
			HomeURL:  "/fr/",
			Logo:     &pages.Logo{Src: "https://shop.test/logo.png", Width: 140, Height: 36},
			BrandCSS: template.CSS(`:root{--merqa-accent:#2b4c3f;--merqa-button:#2b4c3f}`),
		}
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/reviews/", nil))
	if w.Code != 200 {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{`lang="fr-FR"`, `Atelier Roasters`, `https://shop.test/logo.png`, `href="/fr/"`, `href="/fr/account/login"`, `--merqa-accent:#2b4c3f`} {
		if !strings.Contains(body, want) {
			t.Fatalf("branded composer lacks %q:\n%s", want, body)
		}
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "'nonce-") {
		t.Fatalf("csp lacks nonce: %s", csp)
	}
}

func TestPreviewReadOnlyReturns403ErrorCode(t *testing.T) {
	svc := reviews.New(reviews.Deps{
		ReadHost: func(context.Context, string) (uuid.UUID, bool, error) {
			return uuid.New(), true, nil
		},
	})
	r := chi.NewRouter()
	Register(r, svc, slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	cases := []struct {
		path string
		body string
	}{
		{"/api/storefront/v1/reviews/context", `{"order_number":"1001","product_id":0}`},
		{"/api/storefront/v1/reviews/submit", `{"order_number":"1001","product_id":2,"rating":5,"text":"Great","idempotency_key":"abcdefghijklmnop"}`},
		{"/api/storefront/v1/reviews/upload", `{"order_number":"1001","product_id":2,"name":"a.jpg","mime_type":"image/jpeg","bytes":"AA==","idempotency_key":"abcdefghijklmnop"}`},
		{"/api/storefront/v1/reviews/media", `{"order_number":"1001","product_id":2,"id":9}`},
		{"/api/storefront/v1/reviews/request-link", `{"order_number":"#MQ-1001","email":"buyer@example.test"}`},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("POST", "http://tok.preview.test"+tc.path+"?locale=de_DE", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://tok.preview.test")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var resp struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if w.Code != http.StatusForbidden || resp.Error.Code != "preview_read_only" || resp.Error.Message != "In der Theme-Vorschau kannst du keine Bewertungen abgeben oder verwalten." {
			t.Errorf("%s: status=%d code=%q body=%s", tc.path, w.Code, resp.Error.Code, w.Body.String())
		}
	}
}

// The shopper side never sends Woo's internal order id (order-numbers.md): a review body naming
// order_id is refused by validation, before any identity work; order_number is accepted.
func TestReviewRoutesRefuseInternalOrderIDs(t *testing.T) {
	svc := reviews.New(reviews.Deps{
		ReadHost: func(context.Context, string) (uuid.UUID, bool, error) {
			return uuid.New(), true, nil
		},
	})
	r := chi.NewRouter()
	Register(r, svc, slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	post := func(path, body string) int {
		req := httptest.NewRequest("POST", "http://tok.preview.test/api/storefront/v1/reviews"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://tok.preview.test")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	for _, tc := range []struct{ path, field string }{
		{"/context", `"product_id":0`},
		{"/submit", `"product_id":2,"rating":5,"text":"Great","idempotency_key":"abcdefghijklmnop"`},
		{"/upload", `"product_id":2,"name":"a.jpg","mime_type":"image/jpeg","bytes":"AA==","idempotency_key":"abcdefghijklmnop"`},
		{"/media", `"product_id":2,"id":9`},
		{"/request-link", `"email":"buyer@example.test"`},
	} {
		if code := post(tc.path, `{"order_id":42,`+tc.field+`}`); code != http.StatusUnprocessableEntity {
			t.Errorf("%s with order_id: status %d, want 422", tc.path, code)
		}
		// Past validation: the preview host refuses the write itself.
		if code := post(tc.path, `{"order_number":"MQ-1001",`+tc.field+`}`); code != http.StatusForbidden {
			t.Errorf("%s with order_number: status %d, want 403 preview_read_only", tc.path, code)
		}
	}
	if code := post("/request-link", `{"email":"buyer@example.test"}`); code != http.StatusUnprocessableEntity {
		t.Errorf("request-link without order_number: status %d, want 422", code)
	}
}
