package support_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/builtinapps"
	routes "tabcommerce.io/api/internal/http/routes/support"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/domain/support"
	"tabcommerce.io/platform/pgtest"
)

func TestSupportInbox(t *testing.T) {
	db := pgtest.Pool(t)
	router := chi.NewRouter()
	s := support.New(db, t.TempDir())
	api := humachi.New(router, huma.DefaultConfig("Support", "1"))
	builtinapps.Register(api, s)
	routes.NewHandler(s).Register(api)
	owner := identity.WithStore(t.Context(), uuid.New(), pgtest.Store(t, db))
	call := func(ctx context.Context, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const base = "/api/v1/support/conversations"
	call(t.Context(), "GET", base, "", 401)
	staff := identity.WithAccess(t.Context(), accounts.Access{StoreID: uuid.New(), UserID: uuid.New(), Role: "staff"})
	call(staff, "GET", base, "", 403)
	const app = "/api/v1/builtin-apps"
	if raw := call(owner, "GET", app, "", 200); !strings.Contains(raw, "app://support/blocks/chat") || !strings.Contains(raw, `"enabled":false`) {
		t.Fatal(raw)
	}
	call(staff, "PUT", app+"/support", `{"enabled":true}`, 403)
	call(owner, "PUT", app+"/support", `{"enabled":true}`, 200)
	if yes, err := s.Enabled(t.Context()); err != nil || !yes {
		t.Fatal(yes, err)
	}
	th, err := s.Send(t.Context(), strings.Repeat("x", 32), support.Command{Text: "private", IdempotencyKey: "first"})
	if err != nil {
		t.Fatal(err)
	}
	path := base + "/" + th.Conversation.ID.String()
	call(owner, "GET", base+"?q=private", "", 200)
	body := `{"action":"reply","text":"hello","idempotency_key":"response","expected_version":1}`
	call(staff, "POST", path+"/actions", body, 403)
	call(owner, "POST", path+"/actions", body, 200)
	if raw := call(owner, "GET", path+"?after=1", "", 200); !strings.Contains(raw, "hello") || strings.Contains(raw, "private") {
		t.Fatal(raw)
	}
	call(owner, "POST", path+"/actions", strings.Replace(body, "hello", "changed", 1), 409)
}
