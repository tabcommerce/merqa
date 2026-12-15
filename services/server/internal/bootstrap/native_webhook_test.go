package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	api "tabcommerce.io/api/serverruntime"
	jobs "tabcommerce.io/jobs/serverruntime"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

// Drive the Admin routes, the real bus consumer and delivery worker, and a merchant callback.
func TestNativeAdminWebhookDelivery(t *testing.T) {
	ctx := t.Context()
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	dsn := db.Config().ConnString()
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"APP_ENV": "development", "ASSETS_DIR": t.TempDir(), "POSTGRES_DSN": dsn, "SEALING_KEY": key.Encode(), "STOREFRONT_SEALING_PUBLIC_KEY": key.Public().Encode(), "PREVIEW_ORIGIN": "http://{token}.preview.example.test", "STOREFRONT_ORIGIN": "http://{handle}.example.test", "ADMIN_ORIGIN": "http://admin.example.test"} {
		t.Setenv(name, value)
	}
	app, err := api.NewApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer app.ServiceContext.Close()
	type delivered struct {
		Type     string
		Resource struct{ ID int64 }
	}
	hits := make(chan delivered, 16)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d delivered
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			t.Error(err)
		}
		hits <- d
		w.WriteHeader(204)
	}))
	defer receiver.Close()
	owner, token, hook := uuid.New(), uuid.New(), uuid.New()
	session := uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,email,name,password_hash,email_verified_at) VALUES($1,'owner@example.test','Owner','x',now())", owner)
	exec("INSERT INTO memberships(user_id,role) VALUES($1,'owner')", owner)
	exec("INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(sha256($1::bytea),$2,now()+interval '1 hour')", session, owner)
	exec("INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window) VALUES($1,$2,'ERP','{products.read,orders.read,inventory.read,recoveries.read}',sha256($1::uuid::text::bytea),now(),now()+interval '1 day',now())", token, owner)
	dest, err := json.Marshal(map[string]string{"application_id": hook.String(), "url": receiver.URL, "secret": "test_secret_0123456789abcdef01234567"})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := key.Public().Seal(dest)
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES($1,$2,$3,'ERP','{product.changed,product.deleted,inventory.changed,order.fulfilled,checkout.abandoned}','active',1,$4,now(),now())", hook, owner, token, sealed)
	exec("INSERT INTO commerce.orders(id,order_state,source,currency,funds_state,stock_state,price_decimals) VALUES(41,'processing','admin','USD','paid','none',2)")
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "merqa_session", Value: session})
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.Server.Handler.ServeHTTP(w, req)
		if w.Code/100 != 2 {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	var created struct{ Data struct{ ID int64 } }
	body := `{"name":"Mug","stock_quantity":5,"idempotency_key":"mug-create-1234567"}`
	if err := json.Unmarshal(call("POST", "products", body).Body.Bytes(), &created); err != nil || created.Data.ID == 0 {
		t.Fatal(created, err)
	}
	call("POST", "products", body)
	path := fmt.Sprintf("products/%d", created.Data.ID)
	call("PATCH", path, `{"product":{"name":"Cup"}}`)
	call("DELETE", path, "")
	call("POST", "orders/41/status", `{"status":"completed"}`)
	// The native cart's persisted selection is the source of the recovery identity.
	exec(`INSERT INTO commerce.checkout_cart_commits(source_id,session_hash,revision,generation,selection,quote_digest,quote,quote_expires,abandon_at)
 VALUES($1,sha256('session'::bytea),1,1,'{"lines":[{"id":42,"quantity":1}],"billing":{"email":"cart@example.test"}}',sha256('quote'::bytea),'{"currency":"USD","decimals":2,"total":500}',now()+interval '1 hour',now())`, store)
	var recovery int64
	if err := db.QueryRow(ctx, `SELECT resource_id FROM commerce.checkout_recovery_entries WHERE true`).Scan(&recovery); err != nil {
		t.Fatal(err)
	}
	worker, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { defer close(done); done <- jobs.Run(worker, func(func(context.Context) error) {}) }()
	defer func() { cancel(); <-done }()
	deadline := time.After(45 * time.Second)
	want := map[string]int{"product.changed": 2, "product.deleted": 1, "order.fulfilled": 1, "inventory.changed": 1, "checkout.abandoned": 1}
	for range 6 {
		select {
		case d := <-hits:
			want[d.Type]--
			id := created.Data.ID
			if d.Type == "order.fulfilled" {
				id = 41
			} else if d.Type == "checkout.abandoned" {
				id = recovery
			}
			if want[d.Type] < 0 || d.Resource.ID != id {
				t.Fatalf("unexpected callback %+v", d)
			}
		case <-deadline:
			t.Fatalf("missing deliveries %v", want)
		case err := <-done:
			t.Fatalf("worker stopped: %v", err)
		}
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM app_event_deliveries WHERE application_id=$1", hook).Scan(&count); err != nil || count != 6 {
		t.Fatalf("delivery count %d: %v", count, err)
	}
}
