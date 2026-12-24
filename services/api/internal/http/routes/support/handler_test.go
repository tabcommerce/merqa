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
	const duty = "/api/v1/support/duty"
	const pause = `{"paused":true,"expected_version":0,"idempotency_key":"pause"}`
	call(staff, "GET", duty, "", 403)
	call(staff, "PUT", duty, pause, 403)
	call(owner, "PUT", duty, `{"paused":true}`, 422)
	call(owner, "PUT", duty, pause, 200)
	if raw := call(owner, "GET", duty, "", 200); !strings.Contains(raw, `"paused":true`) {
		t.Fatal(raw)
	}
	const capacity = "/api/v1/support/capacity"
	call(staff, "GET", capacity, "", 403)
	call(owner, "GET", capacity, "", 200)
	call(owner, "POST", capacity+"/preview", `{"retention_days":30,"daily_upload_bytes":8388608}`, 200)
	const limit = `{"retention_days":30,"daily_upload_bytes":8388608,"expected_version":0,"idempotency_key":"lower","confirm_expiry":true}`
	call(staff, "PUT", capacity, limit, 403)
	call(owner, "PUT", capacity, limit, 200)
	call(owner, "PUT", capacity, limit, 200)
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

func TestSupportSettings(t *testing.T) {
	db := pgtest.PristinePool(t)
	router := chi.NewRouter()
	s := support.New(db, t.TempDir())
	api := humachi.New(router, huma.DefaultConfig("Support", "1"))
	routes.NewHandler(s).Register(api)
	store := pgtest.Store(t, db)
	owner := identity.WithStore(t.Context(), uuid.New(), store)
	staff := identity.WithAccess(t.Context(), accounts.Access{StoreID: store, UserID: uuid.New(), Role: "staff", Permissions: []string{"support.read", "support.reply"}})
	call := func(ctx context.Context, method, body string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "/api/v1/support/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || (want == 200 && w.Header().Get("Cache-Control") != "private, no-store") {
			t.Fatalf("%s: %d %v %s", method, w.Code, w.Header(), w.Body.String())
		}
		return w.Body.String()
	}
	const open = `{"enabled":true,"expected_version":0,"idempotency_key":"open"}`
	call(t.Context(), "GET", "", 401)
	call(t.Context(), "PUT", open, 401)
	call(staff, "GET", "", 403)
	call(staff, "PUT", open, 403)
	if raw := call(owner, "GET", "", 200); !strings.Contains(raw, `"enabled":false`) || !strings.Contains(raw, `"version":0`) {
		t.Fatal(raw)
	}
	call(owner, "PUT", `{"enabled":true}`, 422)
	call(owner, "PUT", `{"expected_version":0,"idempotency_key":"bad"}`, 422)
	call(owner, "PUT", `{"enabled":true,"expected_version":0,"idempotency_key":"bad key"}`, 422)
	first := call(owner, "PUT", open, 200)
	if !strings.Contains(first, `"enabled":true`) || !strings.Contains(first, `"version":1`) {
		t.Fatal(first)
	}
	if yes, err := s.Enabled(t.Context()); err != nil || !yes {
		t.Fatal(yes, err)
	}
	call(owner, "PUT", `{"enabled":false,"expected_version":0,"idempotency_key":"stale"}`, 409)
	call(owner, "PUT", `{"enabled":false,"expected_version":1,"idempotency_key":"open"}`, 409)
	call(owner, "PUT", `{"enabled":false,"expected_version":1,"idempotency_key":"close"}`, 200)
	if replay := call(owner, "PUT", open, 200); replay != first {
		t.Fatal(replay)
	}
	if raw := call(owner, "GET", "", 200); !strings.Contains(raw, `"enabled":false`) || !strings.Contains(raw, `"version":2`) {
		t.Fatal(raw)
	}
}
