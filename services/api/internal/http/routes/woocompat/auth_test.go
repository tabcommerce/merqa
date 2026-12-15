package woocompat

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http/httptest"
	"strings"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	woo "tabcommerce.io/api/internal/modules/woocompat"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestWooCredentialsOverHTTPSOnly(t *testing.T) {
	db := pgtest.DB(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	user := uuid.New()
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,'auth@example.test','Owner','test')`, user); e != nil {
		t.Fatal(e)
	}
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user); e != nil {
		t.Fatal(e)
	}
	s := integrations.New(integrations.Deps{DB: db})
	c, e := s.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: "ERP", Scopes: []string{"orders.read"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	h := New("admin.test", s, &woo.Service{Orders: orders.New(orders.Deps{DB: db})})
	key, secret := c.WooPair()
	for _, tc := range []struct {
		scheme, method, path, key, secret string
		status                            int
	}{
		{"http", "GET", "orders", key, secret, 401}, {"https", "GET", "orders", "", "", 401}, {"https", "GET", "orders", key, "cs_invalid", 401}, {"https", "GET", "orders", "ck_" + uuid.NewString(), secret, 401}, {"https", "GET", "orders", key, secret, 200}, {"https", "GET", "orders?consumer_key=" + key + "&consumer_secret=" + secret, "", "", 200}, {"https", "GET", "orders?consumer_key=" + key, key, secret, 401}, {"https", "POST", "orders/1/notes", key, secret, 403}, {"https", "DELETE", "products/1", key, secret, 404}} {
		r := httptest.NewRequest(tc.method, tc.scheme+"://admin.test"+Prefix+tc.path, nil)
		if tc.key != "" {
			r.SetBasicAuth(tc.key, tc.secret)
		}
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || strings.Contains(w.Body.String(), secret) {
			t.Fatalf("%s %s: %d", tc.scheme, tc.method, w.Code)
		}
		if tc.status >= 400 {
			var got struct {
				Code, Message string
				Data          struct{ Status int }
			}
			if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Code == "" || got.Message == "" || got.Data.Status != tc.status {
				t.Error(w.Body.String())
			}
		}
	}
	if e = s.Revoke(ctx, user, store, c.Credential.ID); e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "https://admin.test"+Prefix+"orders", nil)
	r.SetBasicAuth(key, secret)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
}
