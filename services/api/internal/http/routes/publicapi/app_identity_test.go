package publicapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/pgtest"
)

func TestAppIdentity(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	user, installation := uuid.New(), uuid.New()
	app := "mq_at_" + strings.Repeat("x", 43)
	_, e := db.Exec(ctx, `WITH u AS (INSERT INTO users(id,email,name,password_hash) VALUES ($1,'owner@example.org','owner','hash') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM u`, user)
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Exec(ctx, `WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256($1),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(id,client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash)
 SELECT $2,'https://example.org/app','demo','{}',sha256('{}'),'{products.read}',id,sha256('family'),sha256('refresh') FROM token`, []byte(app), installation)
	if e != nil {
		t.Fatal(e)
	}
	svc := integrations.New(integrations.Deps{DB: db})
	owner, e := svc.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: "owner", Scopes: []string{"products.read"}, ExpiresAt: time.Now().Add(24 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	router := chi.NewRouter()
	NewHandler(svc, nil, nil, nil, nil).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	denied := httptest.NewRequest("GET", "/api/public/v1/orders", nil)
	denied.Header.Set("Authorization", "Bearer "+app)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, denied)
	if response.Code != 403 {
		t.Fatalf("missing orders.read: %d", response.Code)
	}
	var confirmed bool
	if err := db.QueryRow(ctx, "SELECT confirmed FROM external_apps").Scan(&confirmed); err != nil || confirmed {
		t.Fatal("denial confirmed a pair", err)
	}
	for _, tc := range []struct {
		key        string
		id, client any
	}{{owner.Token, nil, nil}, {app, installation.String(), "https://example.org/app"}} {
		r := httptest.NewRequest("GET", "/api/public/v1/identity", nil)
		r.Header.Set("Authorization", "Bearer "+tc.key)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		var out struct{ Data map[string]any }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Code)
		}
		for key, want := range map[string]any{"installation_id": tc.id, "client_id": tc.client, "store_id": store.String()} {
			if got, ok := out.Data[key]; !ok || got != want {
				t.Fatal(key, got, want)
			}
		}
	}
}
