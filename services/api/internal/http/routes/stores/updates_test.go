package stores

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
)

func TestOwnerUpdateBoundary(t *testing.T) {
	r := chi.NewRouter()
	r.Use(identity.Middleware(func(_ context.Context, token string, _ uuid.UUID) (accounts.Access, error) {
		return accounts.Access{UserID: uuid.New(), StoreID: uuid.New(), Role: token}, nil
	}, false))
	registerUpdates(humachi.New(r, huma.DefaultConfig("test", "1")))
	call := func(role, site, body string, want int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/v1/system-updates", strings.NewReader(body))
		if role != "" {
			req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: role})
		}
		req.Header.Set("Sec-Fetch-Site", site)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("got %d want %d %s", w.Code, want, w.Body.String())
		}
		if want == 200 && !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cacheable")
		}
		return w.Body.String()
	}
	t.Setenv("MERQA_UPDATE_DIR", "")
	check := `{"action":"check"}`
	for _, body := range []string{"", check} {
		call("", "", body, 401)
		call("staff", "", body, 403)
		call("owner", "same-site", body, 401)
	}
	if !strings.Contains(call("owner", "", "", 200), `"enabled":false`) {
		t.Fatal("unsupported installation")
	}
	call("owner", "", check, 503)
	d := t.TempDir()
	t.Setenv("MERQA_UPDATE_DIR", d)
	if err := os.Mkdir(d+"/inbox", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d+"/state.json", []byte(`{"current":"1.0.0","phase":"idle","revision":"1","key":"private"}`), 0600); err != nil {
		t.Fatal(err)
	}
	call("owner", "", `{"action":"install","url":"http://localhost"}`, 422)
	call("owner", "", `{"action":"execute"}`, 422)
	if got := call("owner", "same-origin", check, 200); strings.Contains(got, "private") || !strings.Contains(got, `"phase":"queued"`) {
		t.Fatal(got)
	}
	call("owner", "", check, 409)
}
