package siteverification_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/routes/siteverification"

	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/siteverification"

	"tabcommerce.io/platform/pgtest"
)

type routes struct {
	t     *testing.T
	r     *chi.Mux
	store uuid.UUID
	role  string
}

// newRoutes grants membership in exactly one store. Each request uses the selected role.
func newRoutes(t *testing.T) (*routes, *pgxpool.Pool) {
	t.Helper()
	db := pgtest.Pool(t)

	rt := &routes{t: t, r: chi.NewRouter(), store: pgtest.Store(t, db), role: "owner"}
	user := uuid.New()
	if _, err := db.Exec(t.Context(), "INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','x')", user, user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user) })
	rt.r.Use(identity.Middleware(func(ctx context.Context, token string, id uuid.UUID) (accounts.Access, error) {
		a := accounts.Access{UserID: user, Role: rt.role}
		if token == rt.store.String() {
			a.StoreID = rt.store
		}
		return a, nil
	}, false))
	siteverification.NewHandler(module.New(db)).Register(humachi.New(rt.r, huma.DefaultConfig("test", "1")))
	return rt, db
}

func (rt *routes) call(method, path, body string, store uuid.UUID) (int, string) {
	rt.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: identity.CookieName, Value: store.String()})
	req.Header.Set(identity.StoreHeader, store.String())
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	rt.r.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestSiteVerificationScopedToStore(t *testing.T) {
	const path = "/api/v1/site-verification"
	rt, db := newRoutes(t)
	call := func(method, suffix, body string, store uuid.UUID, want int) string {
		t.Helper()
		got, out := rt.call(method, path+suffix, body, store)
		if got != want {
			t.Fatalf("%s %s: %d %s", method, suffix, got, out)
		}
		return out
	}
	if !strings.Contains(call("GET", "", "", rt.store, 200), `"tags":[]`) {
		t.Fatal("empty list")
	}
	generation := func() int64 {
		var n int64
		if err := db.QueryRow(t.Context(), `SELECT COALESCE((SELECT generation FROM edge_cache_state WHERE true),0)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := generation()
	const input = `{"platform":"google","value":"proof"}`
	rt.role = "staff"
	call("POST", "", input, rt.store, 403)
	rt.role = "owner"
	call("POST", "", input, uuid.New(), 403)
	result := call("POST", "", input, rt.store, 201)
	var saved struct{ Data struct{ ID uuid.UUID } }
	if err := json.Unmarshal([]byte(result), &saved); err != nil || saved.Data.ID == uuid.Nil {
		t.Fatal(result, err)
	}
	call("POST", "", input, rt.store, 409)
	for _, v := range []string{"a", "b", "c", "d"} {
		call("POST", "", `{"platform":"google","value":"`+v+`"}`, rt.store, 201)
	}
	call("POST", "", `{"platform":"google","value":"overflow"}`, rt.store, 409)
	call("DELETE", "/"+saved.Data.ID.String(), "", uuid.New(), 403)
	call("DELETE", "/"+saved.Data.ID.String(), "", rt.store, 204)
	call("DELETE", "/"+saved.Data.ID.String(), "", rt.store, 404)
	if g := generation(); g != before+6 {
		t.Fatalf("generation %d, want %d", g, before+6)
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM audit_events WHERE action IN ('site_verification.add','site_verification.remove') AND outcome='succeeded'").Scan(&n); err != nil || n != 6 {
		t.Fatal(n, err)
	}
}
