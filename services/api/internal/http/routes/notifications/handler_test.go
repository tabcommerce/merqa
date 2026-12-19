package notifications

import (
	"context"
	"encoding/json"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"net/http/httptest"
	"reflect"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
	module "tabcommerce.io/api/internal/modules/notifications"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
	"testing"
)

func TestNotificationSettingsAuthorization(t *testing.T) {
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	key, _ := sealedbox.GenerateKey()
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(module.New(module.Deps{DB: pool, Key: key})).Register(api)
	for _, tc := range []struct {
		method, path, body string
		auth               bool
		want               int
	}{
		{"GET", "settings", "", false, 401},
		{"PUT", "settings", `{"config":{"provider":"resend","from":"shop@example.test","api_key":"secret-must-not-appear"},"revision":0}`, true, 200},
		{"GET", "settings", "", true, 200},
		{"PUT", "settings", `{"config":{"provider":"woo","from":""},"revision":0}`, true, 409},
		{"PUT", "settings", `{"config":{"provider":"woo","from":"shop@example.test"},"revision":1}`, true, 422},
		{"GET", "templates", "", true, 200},
		{"GET", "deliveries", "", false, 401},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/notifications/"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.auth {
			req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("%s %s %d: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret-must-not-appear") {
			t.Fatal("credential exposed")
		}
	}
}

func TestOrderEmailReadContract(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	key, _ := sealedbox.GenerateKey()
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db, Key: key})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	path := "/api/v1/notifications/order-email-deliverability"
	req := httptest.NewRequest("GET", path, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatalf("anonymous read: %d", w.Code)
	}
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req.WithContext(identity.WithStore(req.Context(), uuid.New(), store)))
	var body struct{ Data map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || !reflect.DeepEqual(body.Data, map[string]any{"deliverable": false, "reason": "no_provider", "last_delivered_at": nil, "failed_last_7_days": float64(0), "awaiting_retry": float64(0)}) {
		t.Fatalf("unexpected response: %d %v", w.Code, body.Data)
	}
	cancelled, cancel := context.WithCancel(req.Context())
	cancel()
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req.WithContext(identity.WithStore(cancelled, uuid.New(), store)))
	if w.Code != 503 || strings.Contains(w.Body.String(), `"deliverable":true`) {
		t.Fatalf("unavailable database: %d %s", w.Code, w.Body.String())
	}
}

func TestRetryableOrderDeliveryList(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	id := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,created_at,order_id)
		VALUES($1,'customer_note','failed',now()-interval '2 days',42), (gen_random_uuid(),'customer_code','failed',now(),0)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state)
		SELECT gen_random_uuid(),'new_order','unknown' FROM generate_series(1,100)`); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	req := httptest.NewRequest("GET", "/api/v1/notifications/deliveries?retryable_order_emails=true", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req.WithContext(identity.WithStore(ctx, uuid.New(), store)))
	var result struct {
		Data []struct {
			EventID uuid.UUID `json:"event_id"`
			OrderID int64     `json:"order_id"`
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || len(result.Data) != 1 || result.Data[0].EventID != id || result.Data[0].OrderID != 42 {
		t.Fatalf("older failed order email hidden: HTTP %d, %d events", w.Code, len(result.Data))
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("order references must stay private")
	}
}

func TestTemplateLanguageRoutes(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO store_markets(markets) VALUES('[{"primary":true,"languages":["de_DE","ja_JP"]}]')`); err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	const list = "/api/v1/notifications/templates"
	const doc = list + "/customer_invoice/languages"
	owner := identity.WithStore(t.Context(), uuid.New(), store)
	staff := identity.WithAccess(t.Context(), accounts.Access{StoreID: store, UserID: uuid.New(), Role: "staff"})
	for _, tc := range []struct {
		ctx                context.Context
		method, path, body string
		status             int
		contains           string
	}{
		{owner, "GET", list, "", 200, `"by_language":true`}, {owner, "GET", doc, "", 200, `"default_language":"de"`},
		{t.Context(), "GET", doc, "", 401, "unauthenticated"}, {staff, "GET", doc, "", 403, "permission_required"},
		{staff, "PUT", doc + "/ja", `{"revision":0,"enabled":true}`, 403, "permission_required"},
		{staff, "POST", doc + "/ja/restore", `{"revision":0}`, 403, "permission_required"},
		{owner, "GET", list + "/form_email_code/languages", "", 404, "notification_template_not_found"},
		{owner, "PUT", doc + "/ar", `{"revision":0,"enabled":true}`, 422, "notification_invalid"},
		{owner, "PUT", doc + "/ja", `{"revision":0,"subject":"Japanese","html":"<p>Japanese</p>"}`, 200, `"revision":1`},
		{owner, "POST", doc + "/ja/restore", `{"revision":0}`, 409, "notification_conflict"},
		{owner, "POST", doc + "/ja/restore", `{"revision":1}`, 200, `"revision":2`},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(tc.ctx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) {
			t.Errorf("%s %s: got %d, expected %d containing %q", tc.method, tc.path, w.Code, tc.status, tc.contains)
		}
	}
}

func TestManagedMailLocksConfiguration(t *testing.T) {
	t.Setenv("MERQA_HOST_MAIL_URL", "http://unsafe.invalid")
	r := chi.NewRouter()
	key, _ := sealedbox.GenerateKey()
	NewHandler(module.New(module.Deps{DB: pgtest.Pool(t), Key: key})).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	for _, tc := range []struct{ path, body string }{
		{"settings", `{"config":{"provider":"","from":""},"revision":0}`},
		{"email-feedback/webhook", `{"secret":""}`},
		{"email-feedback/suppressions/remove", `{"address":"a@b.test"}`},
	} {
		method := "PUT"
		if strings.HasSuffix(tc.path, "remove") {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/v1/notifications/"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(identity.WithStore(req.Context(), uuid.New(), uuid.New())))
		if w.Code != 403 {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
}
