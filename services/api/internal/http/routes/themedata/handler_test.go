package themedata

import (
	"context"
	"fmt"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"net/http/httptest"
	"strings"
	"tabcommerce.io/api/internal/modules/accounts"
	"tabcommerce.io/api/internal/modules/developer"
	module "tabcommerce.io/api/internal/modules/themedata"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestThemeDataGatewayBoundary(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	store := pgtest.Store(t, pool)
	// A verified user signs in on an instance without account mail.
	ac := accounts.New(accounts.Deps{DB: pool, Now: time.Now})
	addr := uuid.NewString() + "@example.test"
	hash, err := accounts.HashPassword("test-only-password")
	if err == nil {
		_, err = pool.Exec(ctx, `INSERT INTO users(email,name,password_hash,email_verified_at) VALUES($1,$2,$3,now())`, addr, "Data test", hash)
	}
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := ac.SignIn(ctx, addr, "test-only-password")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID) })
	if _, err = pool.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	auth := developer.New(developer.Deps{DB: pool, Now: func() time.Time { return now }})
	a, err := auth.Start(ctx, "Data test", []string{"theme.read"})
	if err != nil {
		t.Fatal(err)
	}
	if err = auth.Decide(ctx, user.ID, store, a.UserCode, true); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	token, err := auth.Poll(ctx, a.DeviceCode)
	if err != nil {
		t.Fatal(err)
	}
	// The store's own rows answer: it has a product and no connection row. calls counts the requests that
	// reached the store (each reads its market directory once).
	var mug int64
	if err = pool.QueryRow(ctx, `INSERT INTO commerce.products(title,slug,product_kind,status,regular_price) VALUES('Gateway mug','gateway-mug','simple','active',12) RETURNING id`).Scan(&mug); err != nil {
		t.Fatal(err)
	}
	calls := 0
	service := module.New(module.Deps{DB: pool, Markets: func(_ context.Context, id uuid.UUID) (*data.MarketDirectory, error) {
		if id != store {
			t.Fatal("tenant changed")
		}
		calls++
		return &data.MarketDirectory{}, nil
	}})
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	NewHandler(auth, service).Register(api)
	call := func(body, bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/developer/data/page-data", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("X-Merqa-Store", uuid.NewString())
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	valid := `{"protocol_version":1,"schema_version":1,"context":{},"request":{"route":{"kind":"index"},"refs":[],"collection_products":0,"per_page":24}}`
	w := call(valid, token.AccessToken)
	if w.Code != 200 || calls != 1 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("authorized projection: %d %s", w.Code, w.Body)
	}
	if w = call(strings.Replace(valid, `"refs":[]`, fmt.Sprintf(`"refs":[{"kind":"product","id":"%d"}]`, mug), 1), token.AccessToken); w.Code != 200 || calls != 2 ||
		!strings.Contains(w.Body.String(), `"title":"Gateway mug"`) || !strings.Contains(w.Body.String(), `"price_min":1200`) {
		t.Fatalf("native product projection: %d %s", w.Code, w.Body)
	}
	calls = 1
	for _, body := range []string{strings.Replace(valid, `"index"`, `"order"`, 1), strings.Replace(valid, `"refs":[]`, `"refs":[{"kind":"customer","id":"1"}]`, 1), strings.Replace(valid, `"context":{}`, `"context":{"url":"http://127.0.0.1"}`, 1), strings.Replace(valid, `"schema_version":1`, `"schema_version":2`, 1), strings.Replace(valid, `"refs":[]`, `"refs":[],"session":"private"`, 1), fmt.Sprintf(`{"protocol_version":1,"schema_version":1,"context":{},"request":{"route":{"kind":"index"},"refs":[],"data_plan":{"version":1,"selections":[{"root":{"kind":"order","id":"1"},"path":[{"namespace":"private","key":"email"}]}]}}}`)} {
		w = call(body, token.AccessToken)
		if (w.Code != 400 && w.Code != 422) || calls != 1 {
			t.Fatalf("invalid request reached origin: %d %s", w.Code, w.Body)
		}
	}
	if err = auth.Revoke(ctx, user.ID, token.DeviceID); err != nil {
		t.Fatal(err)
	}
	if w = call(valid, token.AccessToken); w.Code != 401 || calls != 1 {
		t.Fatalf("revoked data access: %d", w.Code)
	}
}
