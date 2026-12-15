package externalapps

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
)

func (f *routes) admin(method, path, body string, user uuid.UUID) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/external-apps"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if user != uuid.Nil {
		r = r.WithContext(identity.WithStore(r.Context(), user, f.store))
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	return w
}
func (f *routes) seedApp(t *testing.T, name string) (string, uuid.UUID) {
	t.Helper()
	var id, token uuid.UUID
	err := f.db.QueryRow(t.Context(), `WITH parent AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256($1::text::bytea),'{products.read,orders.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,scopes,token_id,family_hash,refresh_hash,installer_id)
 SELECT $1,$2,$3,sha256('{}'),'{orders.read,products.read}',id,sha256($1::text::bytea),sha256('refresh'),$4 FROM parent RETURNING id,token_id`, f.id+name, name, []byte(`{"merqa":{"app_url":"https://127.0.0.1/snapshot?iss=wrong&extra=1","webhook_hosts":["private-sentinel.test"]}}`), f.owner).Scan(&id, &token)
	if err != nil {
		t.Fatal(err)
	}
	return "/" + id.String(), token
}
func (f *routes) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
func (f *routes) hooks(t *testing.T, token uuid.UUID) {
	t.Helper()
	f.exec(t, `WITH hooks AS (INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at)
 VALUES(gen_random_uuid(),$1,$2,'mixed','{product.changed,order.created}','active',1,'secret-sentinel',now(),now()),
 (gen_random_uuid(),$1,$2,'orders','{order.created}','paused',1,'secret-sentinel',now()-interval '1 day',now())
 RETURNING id)
 INSERT INTO app_event_deliveries(application_id,event_id,topic,revision,state,body,deadline_at,finished_at)
 SELECT hooks.id,gen_random_uuid(),'order.created',1,s,'{}',now(),stamp FROM hooks CROSS JOIN (VALUES('accepted',now()-interval '1 hour'),('failed',now()),('pending',NULL)) t(s,stamp)`, f.owner, token)
}
func success(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
	return w.Body.String()
}

const reduceBody = `{"expected_revision":1,"scopes":["products.read"]}`
const uninstallBody = `{"expected_revision":1}`

func TestExternalAppsAdminIsOwnerOnly(t *testing.T) {
	f := fixture(t)
	id, _ := f.seedApp(t, "A")
	for _, in := range [][3]string{{"GET", "", ""}, {"GET", id, ""}, {"PUT", id, reduceBody}, {"POST", id + "/uninstall", uninstallBody}} {
		for user, want := range map[uuid.UUID]int{uuid.Nil: 401, uuid.New(): 403} {
			w := f.admin(in[0], in[1], in[2], user)
			if w.Code != want {
				t.Fatal(in, w.Code, w.Body.String())
			}
		}
	}
}
func TestExternalAppsAdminReturnsNoSecrets(t *testing.T) {
	f := fixture(t)
	id, token := f.seedApp(t, "A")
	f.hooks(t, token)
	f.exec(t, `INSERT INTO integration_requests SELECT gen_random_uuid(),$1,'read',now()-(n%2)*interval '2 days',now() FROM generate_series(1,1000)n`, token)
	for _, path := range []string{"", id} {
		b := success(t, f.admin("GET", path, "", f.owner))
		for _, secret := range []string{"sentinel", "config", "token_id", "metadata", "hash", "callback", "manifest", "signing_secret", token.String()} {
			if strings.Contains(b, secret) {
				t.Fatal(secret, b)
			}
		}
		for _, want := range []string{"127.0.0.1/snapshot?extra=1", "iss=https%3A%2F%2Fadmin.test", "store_id=" + f.store.String(), `"webhooks":{"total":2,"paused":1,"failing":1}`, `"installed_by":"owner"`} {
			if !strings.Contains(b, want) {
				t.Fatal(want, b)
			}
		}
		if path != "" && !strings.Contains(b, `"requests":{"last_24h":500,"last_7d":1000,"truncated":true}`) {
			t.Fatal(b)
		}
	}
	if f.calls.Load() != 0 {
		t.Fatal("unexpected manifest fetch")
	}
}
func TestScopesCanOnlyBeReduced(t *testing.T) {
	f := fixture(t)
	id, token := f.seedApp(t, "demo")
	f.hooks(t, token)
	for _, bad := range []string{`[]`, `["orders.read","orders.read"]`, `["orders.write"]`, `["products.read","unknown"]`} {
		w := f.admin("PUT", id, `{"expected_revision":1,"scopes":`+bad+"}", f.owner)
		if w.Code != 422 || !strings.Contains(w.Body.String(), "external_app_scopes") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	b := success(t, f.admin("PUT", id, reduceBody, f.owner))
	if strings.Contains(b, "order.created") || !strings.Contains(b, `"topics":["product.changed"]`) || !strings.Contains(b, `"revision":2`) {
		t.Fatal(b)
	}
	var kept bool
	if err := f.db.QueryRow(t.Context(), `SELECT scopes='{products.read}' FROM integration_tokens WHERE id=$1`, token).Scan(&kept); err != nil || !kept {
		t.Fatal(err, kept)
	}
}
func TestStaleRevisionConflicts(t *testing.T) {
	f := fixture(t)
	id, _ := f.seedApp(t, "demo")
	success(t, f.admin("PUT", id, reduceBody, f.owner))
	for _, in := range [][3]string{{"PUT", id, reduceBody}, {"POST", id + "/uninstall", uninstallBody}} {
		w := f.admin(in[0], in[1], in[2], f.owner)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "external_app_conflict") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	b := success(t, f.admin("POST", id+"/uninstall", `{"expected_revision":2}`, f.owner))
	var out struct {
		Data struct {
			Purge time.Time `json:"purge_at"`
		}
	}
	if json.Unmarshal([]byte(b), &out) != nil || time.Until(out.Data.Purge) < 29*24*time.Hour {
		t.Fatal(b)
	}
	if b != success(t, f.admin("POST", id+"/uninstall", `{"expected_revision":1,"data":"delete"}`, f.owner)) {
		t.Fatal("changed retention on retry")
	}
	w := f.admin("PUT", id, reduceBody, f.owner)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "external_app_uninstalled") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestExternalAppsListStates(t *testing.T) {
	f := fixture(t)
	if b := success(t, f.admin("GET", "", "", f.owner)); !strings.Contains(b, `"data":[]`) {
		t.Fatal(b)
	}
	_, token := f.seedApp(t, "Z")
	f.exec(t, `WITH changed AS (UPDATE external_apps SET credential_state='reauthorization_required',family_hash=NULL,refresh_hash=NULL WHERE token_id=$1 RETURNING id),
 revoked AS (UPDATE integration_tokens SET revoked_at=now() WHERE id=$1)
 INSERT INTO audit_events(action,resource_type,resource_id,changes,outcome) SELECT 'external_app.credentials_revoked','external_app',id::text,'{"reason":"refresh_token_reuse"}','succeeded' FROM changed`, token)
	f.seedApp(t, "b")
	purging, _ := f.seedApp(t, "Hidden")
	success(t, f.admin("POST", purging+"/uninstall", `{"expected_revision":1,"data":"delete"}`, f.owner))
	if w := f.admin("GET", purging, "", f.owner); w.Code != 404 || !strings.Contains(w.Body.String(), "external_app_not_found") {
		t.Fatal(w.Code, w.Body.String())
	}
	retained, _ := f.seedApp(t, "A")
	success(t, f.admin("POST", retained+"/uninstall", uninstallBody, f.owner))
	b := success(t, f.admin("GET", "", "", f.owner))
	if strings.Contains(b, "Hidden") || !strings.Contains(b, `"credentials_revoked_reason":"refresh_token_reuse"`) || !strings.Contains(b, `"credentials_revoked_at":"`) || !strings.Contains(b, `"scopes":["products.read","orders.read"]`) || strings.Index(b, `"name":"b"`) > strings.Index(b, `"name":"Z"`) || strings.Index(b, `"name":"Z"`) > strings.Index(b, `"name":"A"`) {
		t.Fatal(b)
	}
	// Immediate cleanup may already have removed Hidden. Age the retained installation to exercise the overdue state.
	f.exec(t, `UPDATE external_apps SET uninstalled_at=now()-interval '2 days',purge_at=now()-interval '25 hours' WHERE name='A'`)
	b = success(t, f.admin("GET", retained, "", f.owner))
	if !strings.Contains(b, `"open_url":null`) || !strings.Contains(b, `"subscriptions":[]`) || !strings.Contains(b, `"purge_delayed":true`) {
		t.Fatal(b)
	}
}
func TestConcurrentAppManagement(t *testing.T) {
	f := fixture(t)
	id, _ := f.seedApp(t, "demo")
	done := make(chan int, 2)
	go func() { done <- f.admin("PUT", id, reduceBody, f.owner).Code }()
	go func() { done <- f.admin("POST", id+"/uninstall", uninstallBody, f.owner).Code }()
	if a, b := <-done, <-done; !(a == 200 && b == 409 || a == 409 && b == 200) {
		t.Fatal(a, b)
	}
}

func TestOnlyCurrentOwnerCanManageAfterInstallerLeaves(t *testing.T) {
	f := fixture(t)
	id, _ := f.seedApp(t, "demo")
	next := uuid.New()
	f.exec(t, `WITH u AS (INSERT INTO users(id,email,name,password_hash) VALUES($1,'next@example.org','next','hash') RETURNING id) INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM u`, next)
	f.exec(t, `DELETE FROM memberships WHERE user_id=$1`, f.owner)
	if w := f.admin("PUT", id, reduceBody, f.owner); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if b := success(t, f.admin("PUT", id, reduceBody, next)); !strings.Contains(b, `"installed_by":null`) {
		t.Fatal(b)
	}
	success(t, f.admin("POST", id+"/uninstall", `{"expected_revision":2}`, next))
}
