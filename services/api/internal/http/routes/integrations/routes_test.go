package integrations

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

const hookSecret = "test_webhook_signing_secret_1234567890"

// routes is the registered handler over a store with an owner.
type routes struct {
	db          *pgxpool.Pool
	store, user uuid.UUID
	call        func(method, path, body string, uid uuid.UUID) *httptest.ResponseRecorder
}

func newRoutes(t *testing.T) routes {
	t.Helper()
	db := pgtest.Pool(t)
	w := routes{db: db, store: pgtest.Store(t, db), user: uuid.New()}
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Integration owner','test')`, w.user, w.user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		db.Exec(ctx, `DELETE FROM application_installations WHERE true`)
		db.Exec(ctx, `DELETE FROM users WHERE id=$1`, w.user)
	})
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, w.user); e != nil {
		t.Fatal(e)
	}
	key, _ := sealedbox.GenerateKey()
	svc := module.New(module.Deps{DB: db, Sealing: key, Now: time.Now, Logger: logger, Audit: audit.New(audit.Deps{DB: db, Logger: logger})})
	r := chi.NewRouter()
	NewHandler(svc).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	w.call = func(method, path, body string, uid uuid.UUID) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if uid != uuid.Nil {
			req = req.WithContext(identity.WithStore(req.Context(), uid, w.store))
		}
		out := httptest.NewRecorder()
		r.ServeHTTP(out, req)
		return out
	}
	return w
}

// answer decodes the data of a response.
func answer[T any](t *testing.T, out *httptest.ResponseRecorder) T {
	t.Helper()
	var body struct {
		Data T `json:"data"`
	}
	if e := json.Unmarshal(out.Body.Bytes(), &body); e != nil {
		t.Fatalf("%d %s: %v", out.Code, out.Body.String(), e)
	}
	return body.Data
}

func webhookBody(revision int64, state string, topics ...string) string {
	destination := `"callback_url":"https://erp.example/hook?capability=private","signing_secret":"` + hookSecret + `"`
	if revision > 0 {
		destination = `"callback_url":"","signing_secret":""`
	}
	raw, _ := json.Marshal(topics)
	return `{"expected_revision":` + string(rune('0'+revision)) + `,"name":"ERP","state":"` + state + `","topics":` + string(raw) + `,` + destination + `}`
}

// The integration routes from creation to deletion: the key appears in two answers only, every write of
// a known object is at its expected revision, and a webhook is reached through its integration.
func TestIntegrationRoutes(t *testing.T) {
	w := newRoutes(t)
	ctx := context.Background()
	id, hook := uuid.New(), uuid.New()
	base := "/api/v1/integrations"
	one := base + "/" + id.String()
	hooks := one + "/webhooks/" + hook.String()
	expires := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	create := `{"id":"` + id.String() + `","name":"ERP","scopes":["products.read","orders.read"],"expires_at":"` + expires + `"}`
	if out := w.call("POST", base, create, uuid.Nil); out.Code != 401 {
		t.Fatalf("anonymous %d", out.Code)
	}
	if out := w.call("POST", base, create, uuid.New()); out.Code != 403 || !strings.Contains(out.Body.String(), "owner_required") {
		t.Fatalf("non-owner %d %s", out.Code, out.Body.String())
	}
	if out := w.call("GET", "/api/v1/integration-catalog", "", uuid.New()); out.Code != 403 {
		t.Fatalf("catalog outside store membership: %d", out.Code)
	}
	out := w.call("GET", "/api/v1/integration-catalog", "", w.user)
	if catalog := answer[IntegrationCatalog](t, out); out.Code != 200 || len(catalog.Scopes) != len(module.OwnerScopes) || len(catalog.Topics) != len(module.Topics) || catalog.MaxLifetimeDays != module.MaxLifetimeDays {
		t.Fatalf("catalog %d %s", out.Code, out.Body.String())
	}
	out = w.call("POST", base, create, w.user)
	made := answer[IntegrationKey](t, out)
	if out.Code != 201 || out.Header().Get("Cache-Control") != "private, no-store" || !strings.HasPrefix(made.Token, "mq_api_") || made.StoreID != w.store || made.Integration.ID != id || made.Integration.Revision != 1 || made.Integration.Status != "active" || made.Integration.Webhooks == nil {
		t.Fatalf("create %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", base, create, w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "credential_exists") {
		t.Fatalf("repeated create %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", base, strings.Replace(strings.Replace(create, id.String(), uuid.NewString(), 1), "orders.read", "imports.read", 1), w.user); out.Code != 422 {
		t.Fatalf("an app platform scope %d %s", out.Code, out.Body.String())
	}

	// Webhooks.
	if out = w.call("PUT", hooks, webhookBody(0, "active", "inventory.changed"), w.user); out.Code != 422 || !strings.Contains(out.Body.String(), "application_scope") {
		t.Fatalf("a topic outside the scopes %d %s", out.Code, out.Body.String())
	}
	out = w.call("PUT", hooks, webhookBody(0, "active", "order.paid", "product.changed"), w.user)
	if got := answer[Webhook](t, out); out.Code != 200 || got.Status != "active" || got.Revision != 1 || got.IntegrationID != id || strings.Contains(out.Body.String(), hookSecret) || strings.Contains(out.Body.String(), "capability") || out.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("create webhook %d %s", out.Code, out.Body.String())
	}
	if out = w.call("PUT", hooks, webhookBody(0, "active", "order.paid"), w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "webhook_conflict") {
		t.Fatalf("repeated webhook create %d %s", out.Code, out.Body.String())
	}
	if out = w.call("GET", hooks, "", w.user); out.Code != 200 {
		t.Fatalf("read webhook %d", out.Code)
	}
	other := uuid.New()
	if out = w.call("POST", base, strings.Replace(create, id.String(), other.String(), 1), w.user); out.Code != 201 {
		t.Fatalf("second integration %d %s", out.Code, out.Body.String())
	}
	foreign := base + "/" + other.String() + "/webhooks/" + hook.String()
	for _, c := range [][3]string{{"GET", foreign, ""}, {"POST", foreign + "/pause", `{"expected_revision":1}`}, {"GET", foreign + "/deliveries", ""}, {"POST", foreign + "/test", `{"event_id":"` + uuid.NewString() + `"}`}} {
		if out = w.call(c[0], c[1], c[2], w.user); out.Code != 404 || !strings.Contains(out.Body.String(), "webhook_not_found") {
			t.Fatalf("%s %s through another integration: %d %s", c[0], c[1], out.Code, out.Body.String())
		}
	}
	if out = w.call("GET", hooks+"/deliveries", "", uuid.New()); out.Code != 403 {
		t.Fatalf("non-owner deliveries %d", out.Code)
	}
	if out = w.call("POST", hooks+"/pause", `{"expected_revision":1}`, w.user); out.Code != 200 || answer[Webhook](t, out).Status != "paused" {
		t.Fatalf("pause %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", hooks+"/test", `{"event_id":"`+uuid.NewString()+`"}`, w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "webhook_conflict") {
		t.Fatalf("test while paused %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", hooks+"/resume", `{"expected_revision":1}`, w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "webhook_conflict") {
		t.Fatalf("resume at a stale revision %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", hooks+"/resume", `{"expected_revision":2}`, w.user); out.Code != 200 || answer[Webhook](t, out).Status != "active" || answer[Webhook](t, out).Revision != 3 {
		t.Fatalf("resume %d %s", out.Code, out.Body.String())
	}
	event := uuid.NewString()
	out = w.call("POST", hooks+"/test", `{"event_id":"`+event+`"}`, w.user)
	if page := answer[WebhookDeliveries](t, out); out.Code != 200 || len(page.Items) != 1 || page.Items[0].EventID.String() != event || page.Items[0].Topic != "app.test" || page.Items[0].State != "pending" || strings.Contains(out.Body.String(), hookSecret) {
		t.Fatalf("test %d %s", out.Code, out.Body.String())
	}
	delivery := answer[WebhookDeliveries](t, out).Items[0].DeliveryID.String()
	if out = w.call("POST", hooks+"/deliveries/"+delivery+"/deliver", "", w.user); out.Code != 200 {
		t.Fatalf("deliver now %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", hooks+"/deliveries/"+delivery+"/retry", "", w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "webhook_conflict") {
		t.Fatalf("retry of a waiting delivery %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", hooks+"/deliveries/"+uuid.NewString()+"/retry", "", w.user); out.Code != 404 || !strings.Contains(out.Body.String(), "webhook_not_found") {
		t.Fatalf("retry of an unknown delivery %d %s", out.Code, out.Body.String())
	}

	// The integration with its webhooks; update and rotation at its revision.
	out = w.call("GET", base, "", w.user)
	if list := answer[[]Integration](t, out); out.Code != 200 || len(list) != 2 || strings.Contains(out.Body.String(), "mq_api_") || strings.Contains(out.Body.String(), "hash") || strings.Contains(out.Body.String(), "store_id") {
		t.Fatalf("list %d %s", out.Code, out.Body.String())
	}
	out = w.call("GET", one, "", w.user)
	if got := answer[Integration](t, out); out.Code != 200 || len(got.Webhooks) != 1 || got.Webhooks[0].ID != hook || strings.Contains(out.Body.String(), "mq_api_") {
		t.Fatalf("read %d %s", out.Code, out.Body.String())
	}
	if out = w.call("PUT", one, `{"expected_revision":1,"name":"ERP","scopes":["products.read"]}`, w.user); out.Code != 422 || !strings.Contains(out.Body.String(), "application_scope") {
		t.Fatalf("dropping a scope a webhook needs %d %s", out.Code, out.Body.String())
	}
	if out = w.call("PUT", one, `{"expected_revision":7,"name":"ERP","scopes":["products.read","orders.read"]}`, w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "integration_conflict") {
		t.Fatalf("update at a stale revision %d %s", out.Code, out.Body.String())
	}
	out = w.call("PUT", one, `{"expected_revision":1,"name":"Warehouse","scopes":["products.read","orders.read","inventory.read"]}`, w.user)
	if got := answer[Integration](t, out); out.Code != 200 || got.Name != "Warehouse" || got.Revision != 2 || len(got.Scopes) != 3 || len(got.Webhooks) != 1 {
		t.Fatalf("update %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", one+"/rotate", `{"expected_revision":1,"expires_at":"`+expires+`"}`, w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "integration_conflict") {
		t.Fatalf("rotation at a stale revision %d %s", out.Code, out.Body.String())
	}
	out = w.call("POST", one+"/rotate", `{"expected_revision":2,"expires_at":"`+expires+`"}`, w.user)
	rotated := answer[IntegrationKey](t, out)
	if out.Code != 200 || !strings.HasPrefix(rotated.Token, "mq_api_") || rotated.Token == made.Token || rotated.Integration.Revision != 3 || len(rotated.Integration.Webhooks) != 1 || out.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("rotate %d %s", out.Code, out.Body.String())
	}
	if out = w.call("GET", "/api/v1/integration-requests", "", w.user); out.Code != 200 {
		t.Fatalf("requests %d %s", out.Code, out.Body.String())
	}

	// Revocation and deletion.
	if out = w.call("DELETE", one, "", w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "credential_active") {
		t.Fatalf("delete active %d %s", out.Code, out.Body.String())
	}
	out = w.call("POST", one+"/revoke", "", w.user)
	if got := answer[Integration](t, out); out.Code != 200 || got.Status != "revoked" || got.RevokedAt == nil || len(got.Webhooks) != 0 {
		t.Fatalf("revoke %d %s", out.Code, out.Body.String())
	}
	if out = w.call("POST", one+"/revoke", "", w.user); out.Code != 200 {
		t.Fatalf("repeated revoke %d", out.Code)
	}
	if out = w.call("GET", hooks, "", w.user); out.Code != 200 || answer[Webhook](t, out).Status != "removed" {
		t.Fatalf("a revoked integration's webhook %d %s", out.Code, out.Body.String())
	}
	if out = w.call("PUT", one+"/webhooks/"+uuid.NewString(), webhookBody(0, "active", "order.paid"), w.user); out.Code != 409 || !strings.Contains(out.Body.String(), "integration_conflict") {
		t.Fatalf("a webhook for a revoked integration %d %s", out.Code, out.Body.String())
	}
	if out = w.call("DELETE", one, "", uuid.New()); out.Code != 403 {
		t.Fatalf("non-owner delete %d", out.Code)
	}
	if out = w.call("DELETE", base+"/"+uuid.NewString(), "", w.user); out.Code != 404 || !strings.Contains(out.Body.String(), "credential_not_found") {
		t.Fatalf("delete unknown %d %s", out.Code, out.Body.String())
	}
	if out = w.call("DELETE", one, "", w.user); out.Code != 204 {
		t.Fatalf("delete revoked %d %s", out.Code, out.Body.String())
	}
	if out = w.call("GET", one, "", w.user); out.Code != 404 {
		t.Fatalf("a deleted integration is readable %d", out.Code)
	}
	var raw string
	if e := w.db.QueryRow(ctx, `SELECT coalesce(json_agg(a)::text,'') FROM audit_events a WHERE true`).Scan(&raw); e != nil || strings.Contains(raw, hookSecret) || strings.Contains(raw, "capability") || strings.Contains(raw, "mq_api_") {
		t.Fatalf("audit %s %v", raw, e)
	}
	for _, action := range []string{"integration.create", "integration.update", "integration.rotate", "integration.revoke", "integration.delete", "webhook.command", "webhook.test", "webhook.deliver"} {
		if !strings.Contains(raw, `"`+action+`"`) {
			t.Errorf("no audit event for %s", action)
		}
	}
}

// Delivery records page through the route: an opaque cursor, nothing of the body or destination in the
// answer, and refusals before any read for a foreign member or an unbounded cursor.
func TestWebhookDeliveryPagination(t *testing.T) {
	w := newRoutes(t)
	ctx := context.Background()
	integration, id := uuid.New(), uuid.New()
	create := `{"id":"` + integration.String() + `","name":"ERP","scopes":["products.read"],"expires_at":"` + time.Now().Add(48*time.Hour).UTC().Format(time.RFC3339) + `"}`
	if out := w.call("POST", "/api/v1/integrations", create, w.user); out.Code != 201 {
		t.Fatalf("create %d %s", out.Code, out.Body.String())
	}
	if _, e := w.db.Exec(ctx, `INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES($1,$2,$3,'History',ARRAY['product.changed'],'active',1,'\x01',now(),now())`, id, w.user, integration); e != nil {
		t.Fatal(e)
	}
	if _, e := w.db.Exec(ctx, `INSERT INTO app_event_deliveries(event_id,application_id,revision,topic,body,state,attempts,total_attempts,last_status,reason,next_attempt_at,deadline_at,created_at,finished_at)
SELECT gen_random_uuid(),$1,1,'product.changed','{"must-not-leak":1}','failed',6,6,503,'attempt_limit',now(),now()+interval '1 day',now()-make_interval(secs => g),now() FROM generate_series(1,101) g`, id); e != nil {
		t.Fatal(e)
	}
	page := func(uid uuid.UUID, cursor string) *httptest.ResponseRecorder {
		return w.call("GET", "/api/v1/integrations/"+integration.String()+"/webhooks/"+id.String()+"/deliveries?cursor="+url.QueryEscape(cursor), "", uid)
	}
	out := page(w.user, "")
	wire := answer[struct {
		Items []struct {
			CreatedAt time.Time  `json:"created_at"`
			UpdatedAt time.Time  `json:"updated_at"`
			Due       *time.Time `json:"due"`
		} `json:"items"`
		Warning json.RawMessage `json:"capture_warning"`
	}](t, out)
	if len(wire.Items) == 0 || wire.Items[0].CreatedAt.IsZero() || wire.Items[0].UpdatedAt.IsZero() || wire.Items[0].Due != nil || string(wire.Warning) != "null" {
		t.Fatal("invalid delivery timestamps or warning")
	}
	first := answer[WebhookDeliveries](t, out)
	if out.Code != 200 || len(first.Items) != 100 || first.NextCursor == "" || strings.Contains(out.Body.String(), "must-not-leak") || out.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("page %d %s", out.Code, out.Body.String()[:min(200, out.Body.Len())])
	}
	out = page(w.user, first.NextCursor)
	if second := answer[WebhookDeliveries](t, out); out.Code != 200 || second.NextCursor != "" || len(second.Items) != 1 || second.Items[0].Reason != "attempt_limit" || second.Items[0].HTTPStatus != 503 {
		t.Fatalf("second page %d %s", out.Code, out.Body.String())
	}
	if out = page(w.user, "invalid"); out.Code != 422 {
		t.Fatalf("invalid cursor %d", out.Code)
	}
	if out = page(uuid.New(), first.NextCursor); out.Code != 403 {
		t.Fatalf("foreign %d", out.Code)
	}
	if out = page(w.user, strings.Repeat("a", 257)); out.Code != 422 {
		t.Fatalf("unbounded cursor %d", out.Code)
	}
}
