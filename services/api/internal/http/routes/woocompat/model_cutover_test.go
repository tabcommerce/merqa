package woocompat

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	woo "tabcommerce.io/api/internal/modules/woocompat"
	"tabcommerce.io/platform/pgtest"
)

func TestERPAccessAfterCutover(t *testing.T) {
	ctx := t.Context()
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	user := uuid.New()
	if _, err := db.Exec(ctx, `WITH owner AS (INSERT INTO users(id,email,name,password_hash) VALUES($1,'cutover@example.test','Owner','test') RETURNING id)
 INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM owner`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_state) VALUES(710,'processing'),(711,'processing')`); err != nil {
		t.Fatal(err)
	}
	tokens := integrations.New(integrations.Deps{DB: db})
	h := New("admin.test", tokens, &woo.Service{Orders: orders.New(orders.Deps{DB: db})})
	for _, missing := range []string{"orders.read", "orders.write", "shipments.write"} {
		scopes := []string{}
		for _, scope := range []string{"orders.read", "orders.write", "shipments.write"} {
			if scope != missing {
				scopes = append(scopes, scope)
			}
		}
		c, err := tokens.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: "ERP " + missing, Scopes: scopes, ExpiresAt: time.Now().Add(48 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		key, secret := c.WooPair()
		call := func(method, host, path, body string, status int) string {
			t.Helper()
			r := httptest.NewRequest(method, "https://"+host+Prefix+path, strings.NewReader(body))
			q := r.URL.Query()
			q.Set("consumer_key", key)
			q.Set("consumer_secret", secret)
			r.URL.RawQuery = q.Encode()
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			link := w.Header().Get("Link")
			if w.Code != status || strings.Contains(link+w.Body.String(), secret) || strings.Contains(link+w.Body.String(), key) {
				t.Fatalf("%s without %s: status %d or credentials in response", method, missing, w.Code)
			}
			return link
		}
		call("PUT", "admin.test", "orders/710", `{"status":"completed"}`, 403)
		call("GET", "shop.test", "orders", "", 404)
		if missing != "orders.read" {
			link := call("GET", "admin.test", "orders?per_page=1", "", 200)
			target, _, _ := strings.Cut(strings.TrimPrefix(link, "<"), ">")
			u, err := url.Parse(target)
			if err != nil || u.Host != "admin.test" || u.Query().Get("cursor") == "" || u.Query().Has("consumer_secret") || u.Query().Has("consumer_key") {
				t.Fatal("invalid or unsafe ERP pagination link")
			}
		}
		if err := tokens.Revoke(ctx, user, store, c.Credential.ID); err != nil {
			t.Fatal(err)
		}
		call("GET", "admin.test", "orders", "", 401)
	}
	var unchanged bool
	if err := db.QueryRow(ctx, `SELECT order_state='processing' AND version=1
 AND NOT EXISTS(SELECT FROM commerce.order_fulfillments WHERE order_id=710)
 AND NOT EXISTS(SELECT FROM commerce.order_notes WHERE order_id=710) FROM commerce.orders WHERE id=710`).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("unauthorized completion changed the order: %v", err)
	}
}
