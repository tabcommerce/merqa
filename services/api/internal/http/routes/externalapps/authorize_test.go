package externalapps

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/externalapps"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/pgtest"
)

type routes struct {
	db           *pgxpool.Pool
	id           string
	owner, store uuid.UUID
	calls        atomic.Int32
	router       http.Handler
}

func fixture(t *testing.T) *routes {
	t.Setenv("APP_ENV", "development")
	db := pgtest.PristinePool(t)
	f := &routes{db: db, owner: uuid.New(), store: pgtest.Store(t, db)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"client_id":"http://%s/client","client_name":"Demo","scope":"orders.read","redirect_uris":["https://127.0.0.1/cb"],"merqa":{"manifest_version":1,"app_url":"https://127.0.0.1/open?iss=wrong&extra=1"}}`, r.Host)
	}))
	t.Cleanup(srv.Close)
	f.id = srv.URL + "/client"
	if _, err := db.Exec(t.Context(), `WITH u AS (INSERT INTO users(id,email,name,password_hash) VALUES($1,'owner@example.org','owner','hash') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM u`, f.owner); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewHandler(module.New(db, "https://admin.test", time.Now)).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	f.router = r
	return f
}
func (f *routes) call(path string, user uuid.UUID) *httptest.ResponseRecorder {
	in := map[string]string{"client_id": f.id}
	if path != "lookup" {
		in = map[string]string{"response_type": "code", "client_id": f.id, "redirect_uri": "https://127.0.0.1/cb", "scope": "orders.read", "state": "ok", "code_challenge": strings.Repeat("a", 43), "code_challenge_method": "S256"}
		if path == "authorizations" {
			in["manifest_digest"] = ""
			in["decision"] = "deny"
		}
	}
	b, _ := json.Marshal(in)
	r := httptest.NewRequest("POST", "/api/v1/external-apps/"+path, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	if user != uuid.Nil {
		r = r.WithContext(identity.WithStore(r.Context(), user, f.store))
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	return w
}
func TestPreviewRequiresOwnerBeforeAnyFetch(t *testing.T) {
	f := fixture(t)
	for _, path := range []string{"lookup", "authorizations/preview", "authorizations"} {
		for user, want := range map[uuid.UUID]int{uuid.Nil: 401, uuid.New(): 403} {
			w := f.call(path, user)
			if w.Code != want || f.calls.Load() != 0 {
				t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
			}
		}
	}
}
func TestOwnerLookup(t *testing.T) {
	f := fixture(t)
	w := f.call("lookup", f.owner)
	var res struct {
		Data module.AppLookup `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 || res.Data.OpenURL == nil || res.Data.ClientID != f.id || res.Data.Verified || !strings.Contains(w.Body.String(), `"revoked":false`) || res.Data.InstallationID != nil || !strings.Contains(w.Body.String(), `"icon_url":null`) {
		t.Fatal(w.Code, w.Body.String())
	}
	u, _ := url.Parse(*res.Data.OpenURL)
	if u.Query().Get("iss") != "https://admin.test" || u.Query().Get("store_id") != f.store.String() || u.Query().Get("extra") != "1" {
		t.Fatal(u)
	}
	for _, path := range []string{"authorizations/preview", "authorizations"} {
		w = f.call(path, f.owner)
		if path == "authorizations/preview" && !strings.Contains(w.Body.String(), `"revoked":false`) {
			t.Error(w.Body.String())
		}
		if w.Code != 200 || f.calls.Load() != 1 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}

func TestInvalidMetadataDetails(t *testing.T) {
	for _, tc := range []struct{ path, contentType, body, field, reason string }{
		{"lookup", "application/json", `{"private_value":`, "$", "invalid_json"},
		{"authorizations/preview", "application/json", `{"client_id":"ID","client_name":"Demo","merqa":{"manifest_version":1,"app_url":"http://private_value.test"}}`, "merqa.app_url", "not_https"},
		{"authorizations", "application/json", `{"client_id":"ID","private_value":true}`, "client_name", "missing"},
		{"lookup", "text/plain", "private_value", "$", "invalid_content_type"},
		{"lookup", "application/json", strings.Repeat("private_value", 3000), "$", "too_long"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			f := fixture(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				fmt.Fprint(w, strings.Replace(tc.body, "ID", "http://"+r.Host+"/client", 1))
			}))
			defer srv.Close()
			f.id = srv.URL + "/client"
			w := f.call(tc.path, f.owner)
			var res platformhttp.ErrorEnvelope
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 422 || res.Error.Code != "app_metadata_invalid" || len(res.Error.Details) != 1 {
				t.Fatal(w.Code, w.Body.String())
			}
			d := res.Error.Details[0]
			if d.Field != tc.field || d.Details["reason"] != tc.reason || d.Message == "" || strings.Contains(w.Body.String(), "private_value") {
				t.Fatal(w.Body.String())
			}
		})
	}
}
