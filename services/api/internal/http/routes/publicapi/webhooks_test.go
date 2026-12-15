package publicapi

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"strings"
	"tabcommerce.io/api/internal/modules/customdata"
	domain "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/sealedbox"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/pgtest"
)

func hookAPI(t *testing.T) (*pgxpool.Pool, string, string, func(string, string, string, string) *httptest.ResponseRecorder) {
	return testAppAPI(t, "/webhooks")
}
func testAppAPI(t *testing.T, prefix string) (*pgxpool.Pool, string, string, func(string, string, string, string) *httptest.ResponseRecorder) {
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
 SELECT $2,'https://example.org/app','demo','{"merqa":{"webhook_hosts":["example.org"]}}',sha256('{}'),'{products.read}',id,sha256('family'),sha256('refresh') FROM token`, []byte(app), installation)
	if e != nil {
		t.Fatal(e)
	}
	key, _ := sealedbox.GenerateKey()
	svc := integrations.New(integrations.Deps{DB: db, Sealing: key})
	owner, e := svc.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: "owner", Scopes: []string{"products.read"}, ExpiresAt: time.Now().Add(24 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	router := chi.NewRouter()
	NewHandler(svc, nil, nil, nil, nil).WithAppFields(customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db, Usage: domain.ApplyUsage, CursorRoot: "test"}})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	return db, app, owner.Token, func(key, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/public/v1"+prefix+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
}
func TestWebhookRoutesAdmitAppTokensOnly(t *testing.T) {
	_, _, owner, call := hookAPI(t)
	id := "/" + uuid.NewString()
	for path, method := range map[string]string{"": http.MethodGet, id: "GET", id + "/pause": "POST", id + "/resume": "POST", id + "/remove": "POST", id + "/deliveries": "GET", id + "/deliveries/" + uuid.NewString() + "/retry": "POST", "/" + uuid.NewString(): "PUT"} {
		w := call(owner, method, path, "{}")
		if w.Code != 403 || !strings.Contains(w.Body.String(), "app_credential_required") {
			t.Fatal(method, path, w.Code)
		}
	}
}
func TestAppManagedWebhookDeliversAndRetries(t *testing.T) {
	db, app, _, call := hookAPI(t)
	id := uuid.New()
	path := "/" + id.String()
	body := `{"expected_revision":0,"name":"demo","state":"active","topics":["product.changed"],"callback_url":"https://example.org/private","signing_secret":"test012345678901234567890123456789"}`
	check := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := call(app, method, path, body)
		if w.Code != 200 || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "test0123") {
			t.Fatal(w.Code, path)
		}
		return w
	}
	check("PUT", path, body)
	check("GET", path, "")
	if !strings.Contains(check("GET", "", "").Body.String(), id.String()) {
		t.Fatal("missing webhook")
	}
	// Jobs owns network delivery, tested by TestAppWebhookSurvivesCredentialRevocation.
	var delivery uuid.UUID
	if err := db.QueryRow(t.Context(), `INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,attempts,total_attempts,next_attempt_at,deadline_at,created_at,finished_at)
 VALUES(gen_random_uuid(),$1,1,'product.changed','{}','failed',6,6,now(),now()+interval '24 hours',now(),now()) RETURNING id`, id).Scan(&delivery); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(check("GET", path+"/deliveries", "").Body.String(), delivery.String()) {
		t.Fatal("missing delivery")
	}
	if !strings.Contains(check("POST", path+"/deliveries/"+delivery.String()+"/retry", "").Body.String(), "pending") {
		t.Fatal("retry not queued")
	}
	check("POST", path+"/pause", `{"expected_revision":1}`)
	check("POST", path+"/resume", `{"expected_revision":2}`)
	check("POST", path+"/remove", `{"expected_revision":3}`)
	if strings.Contains(check("GET", "", "").Body.String(), id.String()) {
		t.Fatal("removed hook listed")
	}
}
