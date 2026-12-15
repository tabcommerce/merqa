package feeds_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/http/openapi"
	routes "tabcommerce.io/api/internal/http/routes/feeds"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/feeds"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
)

func TestProductFeedIDSettings(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	peerDB := pgtest.IsolatedPool(t)
	store, other, user := pgtest.Store(t, db), pgtest.Store(t, peerDB), uuid.New()
	_, err := db.Exec(ctx, "INSERT INTO users(id,name,email,password_hash) VALUES($1,'Staff',$2,'x')", user, user.String()+"@example.test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(ctx, "DELETE FROM users WHERE id=$1", user) })
	makeRouter := func(db *pgxpool.Pool) *chi.Mux {
		r := chi.NewRouter()
		h := routes.Handler{Service: &feeds.Service{Q: sqlc.New(db), DB: db, Objects: assetstore.NewDirectoryThemeObjects(t.TempDir()), Origin: "https://feeds.example"}}
		h.Register(openapi.NewAPI(r, "development", slog.New(slog.DiscardHandler)))
		return r
	}
	r, peer := makeRouter(db), makeRouter(peerDB)
	call := func(method, path, body string, store uuid.UUID, allow bool, want int) string {
		t.Helper()
		a := accounts.Access{UserID: user, StoreID: store, Role: "staff"}
		if allow {
			a.Permissions = []string{"settings.manage"}
		}
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router := r
		if store == other {
			router = peer
		}
		router.ServeHTTP(w, req.WithContext(identity.WithAccess(ctx, a)))
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	put := func(body string, allow bool, code int) string {
		return call("PUT", "/api/v1/feeds/ids", body, store, allow, code)
	}
	body := `{"destination":"default","choice":"known","kind":"sku"}`
	call("GET", "/api/v1/feeds", "", store, false, 403)
	put(body, false, 403)
	put(body, true, 200)
	if raw := put(body, true, 200); !strings.Contains(raw, `"revision":2`) {
		t.Fatal("reaffirming the choice must invalidate pending import replacements", raw)
	}
	put(`{"destination":"google","choice":"imported"}`, true, 422)
	put(`{"destination":"meta","choice":"known","kind":"woo_id"}`, true, 200)
	var response struct{ Data feeds.FeedStatus }
	if err = json.Unmarshal([]byte(call("GET", "/api/v1/feeds", "", store, true, 200)), &response); err != nil {
		t.Fatal(err)
	}
	g, m := response.Data.Destinations[0].ProductIDs, response.Data.Destinations[1].ProductIDs
	if !g.InheritsDefault || g.Effective.Base != "sku" || m.InheritsDefault || !m.Effective.Default() {
		t.Fatal(g, m)
	}
	if raw := call("GET", "/api/v1/feeds", "", other, true, 200); strings.Contains(raw, `"base":"sku"`) {
		t.Fatal(raw)
	}
	if raw := put(`{"destination":"meta","choice":"inherit"}`, true, 200); !strings.Contains(raw, `"base":"sku"`) {
		t.Fatal(raw)
	}
	var count int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE user_id=$1 AND action='feeds.change_id_rule'", user).Scan(&count); err != nil || count != 4 {
		t.Fatal(count, err)
	}
}
