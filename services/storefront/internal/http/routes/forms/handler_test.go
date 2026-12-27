package forms

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/forms"
)

func TestFormErrorsUsePageLocale(t *testing.T) {
	platformhttp.InstallHumaErrorEnvelope()
	r := chi.NewRouter()
	svc := forms.New(forms.Deps{Host: func(context.Context, string) (uuid.UUID, error) { return uuid.New(), nil }})
	Register(r, svc, slog.New(slog.NewTextHandler(io.Discard, nil)), false, "")
	for _, tc := range []struct {
		path, body, want string
		status           int
	}{
		{"contact", `{"form_id":7,"revision":1,"name":"Sam","email":"sam@example.test","text":"Hello","fields":[],"idempotency_key":"abcdefghijklmnop"}`, "提交被拒绝", 403},
		{"subscribe", `{"email":"sam@example.test","consent":false,"idempotency_key":"abcdefghijklmnop"}`, "请明确同意订阅", 422},
	} {
		req := httptest.NewRequest("POST", "http://shop.test/api/storefront/v1/forms/"+tc.path+"?locale=zh-CN", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://shop.test")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
}
