package customerevents_test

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
	"tabcommerce.io/api/internal/http/routes/customerevents"
	"tabcommerce.io/api/internal/integrations/meta"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/customerevents"
	"tabcommerce.io/platform/metagraph/metagraphtest"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

type routes struct {
	t     *testing.T
	r     *chi.Mux
	store uuid.UUID
	role  string
	fake  *metagraphtest.Fake
}

// newRoutes serves the customer events routes for one store's owner against the test database and the Graph double.
func newRoutes(t *testing.T) (*routes, *pgxpool.Pool) {
	t.Helper()
	db := pgtest.Pool(t)
	fake := metagraphtest.New()
	t.Cleanup(fake.Close)
	key, _ := sealedbox.GenerateKey()
	rt := &routes{t: t, r: chi.NewRouter(), store: pgtest.Store(t, db), role: "owner", fake: fake}
	user := uuid.New()
	rt.r.Use(identity.Middleware(func(ctx context.Context, token string, id uuid.UUID) (accounts.Access, error) {
		a := accounts.Access{UserID: user, Role: rt.role}
		if token == rt.store.String() {
			a.StoreID = rt.store
		}
		return a, nil
	}, false))
	customerevents.NewHandler(module.New(module.Deps{DB: db, Key: key, Meta: &meta.Client{HTTP: fake.HTTP()}})).Register(humachi.New(rt.r, huma.DefaultConfig("test", "1")))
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

func TestTagManagerAtCustomerEvents(t *testing.T) {
	const path = "/api/v1/customer-events/google-tag-manager"
	rt, db := newRoutes(t)
	container := func(body string) string {
		t.Helper()
		var out struct {
			Data struct {
				ContainerID string `json:"container_id"`
			}
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return out.Data.ContainerID
	}
	if code, body := rt.call("GET", path, "", rt.store); code != 200 || container(body) != "" {
		t.Fatalf("empty read: %d %s", code, body)
	}
	before := generation(t, db, rt.store)
	if code, body := rt.call("PUT", path, `{"container_id":" gtm-ab12cd "}`, rt.store); code != 200 || container(body) != "GTM-AB12CD" {
		t.Fatalf("save: %d %s", code, body)
	}
	if generation(t, db, rt.store) != before+1 {
		t.Fatal("saving a container left the store's cached pages valid")
	}
	if code, body := rt.call("PUT", path, `{"container_id":"https://x.example"}`, rt.store); code != 422 || !strings.Contains(body, "google_invalid_input") {
		t.Fatalf("malformed container: %d %s", code, body)
	}
	if code, body := rt.call("GET", path, "", rt.store); code != 200 || container(body) != "GTM-AB12CD" {
		t.Fatalf("refused save changed the container: %d %s", code, body)
	}
	if code, _ := rt.call("GET", path, "", uuid.New()); code != 403 {
		t.Fatalf("another store's container: %d", code)
	}
	if code, body := rt.call("PUT", path, `{"container_id":""}`, rt.store); code != 200 || container(body) != "" || generation(t, db, rt.store) != before+2 {
		t.Fatalf("clear: %d %s", code, body)
	}
	if code, _ := rt.call("GET", "/api/v1/channels/google/tag-manager", "", rt.store); code != 404 {
		t.Fatalf("old path still served: %d", code)
	}
}

func generation(t *testing.T, db *pgxpool.Pool, store uuid.UUID) (n int64) {
	t.Helper()
	if err := db.QueryRow(context.Background(), `SELECT COALESCE((SELECT generation FROM edge_cache_state WHERE true),0)`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
