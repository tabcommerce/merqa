package publicapi

import (
	"context"
	"errors"
	"fmt"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestPublicAPIIsolationAndWrites(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	user := uuid.New()
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'API owner','test')`, user, user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, user) })
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user); e != nil {
		t.Fatal(e)
	}
	tokens := integrations.New(integrations.Deps{DB: db, Now: time.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	made, e := tokens.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: "Read integration", Scopes: []string{"products.read"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status,manage_stock) VALUES(7,'Item','item','simple','draft',true)`); err != nil {
		t.Fatal(err)
	}
	business := products.New(products.Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: logger})})
	NewHandler(tokens, business, nil, nil, nil).Register(api)
	call := func(method, path, body, bearer, storeHeader string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", bearer)
		r.Header.Set("X-Merqa-Store", storeHeader)
		// Even an already authenticated browser context grants no external access.
		r = r.WithContext(identity.WithStore(r.Context(), user, store))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/api/public/v1/identity", "", "", ""); w.Code != 401 {
		t.Fatalf("cookie bypass %d %s", w.Code, w.Body.String())
	}
	auth := "Bearer " + made.Token
	if w := call("GET", "/api/public/v1/identity", "", auth, ""); w.Code != 200 || !strings.Contains(w.Body.String(), store.String()) || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("independent bearer %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", "/api/public/v1/identity", "", auth, uuid.NewString()); w.Code != 422 {
		t.Fatalf("store injection %d", w.Code)
	}
	if w := call("PATCH", "/api/public/v1/products/7", `{"product":{"name":"Denied"}}`, auth, ""); w.Code != 403 {
		t.Fatalf("write scope %d", w.Code)
	}
	if w := call("GET", "/api/public/v1/orders", "", auth, ""); w.Code != 403 {
		t.Fatalf("an order read without orders.read %d", w.Code)
	}
	if w := call("GET", "/api/public/v1/payments", "", auth, ""); w.Code != 404 {
		t.Fatalf("unexpected payments exposure %d", w.Code)
	}
	writer, e := tokens.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: "Write integration", Scopes: []string{"products.write", "inventory.write"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	writeAuth := "Bearer " + writer.Token
	if w := call("POST", "/api/public/v1/products", `{"name":"Hat","type":"variable","options":[{"name":"Color","values":[{"name":"Blue"}]}]}`, writeAuth, ""); w.Code != 201 || !strings.Contains(w.Body.String(), `"has_variants":false`) {
		t.Fatalf("product options %d %s", w.Code, w.Body.String())
	}
	if w := call("POST", "/api/public/v1/products", `{"name":"Hat","attributes":[]}`, writeAuth, ""); w.Code != 422 {
		t.Fatalf("obsolete field %d", w.Code)
	}
	var hat, variant int64
	if err := db.QueryRow(ctx, `SELECT id FROM commerce.products WHERE title='Hat'`).Scan(&hat); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `WITH v AS (INSERT INTO commerce.product_variants(product_id) VALUES($1) RETURNING id)
    INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v CROSS JOIN commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id WHERE o.product_id=$1 RETURNING variant_id`, hat).Scan(&variant); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/public/v1/products/%d/variations", hat)
	body := fmt.Sprintf(`{"variations":[{"id":%d,"selected_options":[{"name":"color","value":"blue"}]}]}`, variant)
	if w := call("PATCH", path, body, writeAuth, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"value_id":`) {
		t.Fatalf("public variant %d %s", w.Code, w.Body.String())
	}
	if w := call("GET", path, "", auth, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"selected_options":`) || strings.Contains(w.Body.String(), `"attributes"`) {
		t.Fatalf("public variant read %d %s", w.Code, w.Body.String())
	}
	readProduct := func() (string, string, int64) {
		t.Helper()
		var name, slug string
		var version int64
		if err := db.QueryRow(ctx, `SELECT title,slug,version FROM commerce.products WHERE id=7`).Scan(&name, &slug, &version); err != nil {
			t.Fatal(err)
		}
		return name, slug, version
	}
	if w := call("PATCH", "/api/public/v1/products/7", `{"product":{"name":"Updated"}}`, writeAuth, ""); w.Code != 200 {
		t.Fatalf("native update %d %s", w.Code, w.Body.String())
	}
	name, slug, revision := readProduct()
	if name != "Updated" || slug != "item" || revision != 2 {
		t.Fatal(name, slug, revision)
	}
	if w := call("PATCH", "/api/public/v1/products/7", `{"product":{"stock_quantity":2}}`, writeAuth, ""); w.Code != 422 {
		t.Fatalf("quantity bypass %d", w.Code)
	}
	if _, _, after := readProduct(); after != revision {
		t.Fatal("rejected update changed revision")
	}
	if w := call("POST", "/api/public/v1/inventory/7", `{"expected_quantity":9,"quantity":2}`, writeAuth, ""); w.Code != 409 {
		t.Fatalf("native stock conflict %d %s", w.Code, w.Body.String())
	}
	if w := call("PATCH", "/api/public/v1/products/7", `{"product":{"name":"Updated"},"store_id":"`+uuid.NewString()+`"}`, writeAuth, ""); w.Code != 422 {
		t.Fatalf("body store injection %d", w.Code)
	}
	receipts, e := tokens.Requests(ctx, user, store)
	if e != nil || len(receipts) < 4 {
		t.Fatalf("request diagnostics %+v %v", receipts, e)
	}
	if e = tokens.Revoke(ctx, user, store, made.Credential.ID); e != nil {
		t.Fatal(e)
	}
	if w := call("GET", "/api/public/v1/identity", "", auth, ""); w.Code != 401 {
		t.Fatalf("revocation %d", w.Code)
	}
}

// Every public operation passes the plan gate (api_access, or the app's plan feature), so each one
// declares the 402 feature_required it can answer (apps.md "Plan feature", public-admin-api.md).
func TestPublicOperationsDeclareThePlanRefusal(t *testing.T) {
	api := humachi.New(chi.NewRouter(), huma.DefaultConfig("test", "1"))
	NewHandler(nil, nil, nil, nil, nil).Register(api)
	seen := 0
	for path, item := range api.OpenAPI().Paths {
		for _, op := range []*huma.Operation{item.Get, item.Post, item.Put, item.Patch, item.Delete} {
			if op == nil {
				continue
			}
			seen++
			if op.Responses["402"] == nil {
				t.Errorf("%s %s does not declare 402", op.Method, path)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no public operations registered")
	}
}

// A key stops being admitted the moment its integration is revoked, it expires, or it is rotated out:
// the next request with it answers 401 (invalid_credential), whatever its scopes, and nothing but a
// rotation of an integration that is not revoked issues a key that is admitted again.
func TestRevokedExpiredAndRotatedCredentialsAreRefused(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	store := pgtest.Store(t, db)
	user := uuid.New()
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'API owner','test')`, user, user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, user) })
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, user); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	tokens := integrations.New(integrations.Deps{DB: db, Now: func() time.Time { return now }, Logger: logger})
	router := chi.NewRouter()
	NewHandler(tokens, products.New(products.Deps{DB: db, Audit: audit.New(audit.Deps{DB: db, Logger: logger})}), nil, nil, nil).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	status := func(key string) (int, string) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/public/v1/identity", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	admitted := func(step, key string) {
		t.Helper()
		if code, body := status(key); code != 200 || !strings.Contains(body, `"products.read"`) {
			t.Fatalf("%s: %d %s", step, code, body)
		}
	}
	refused := func(step, key string) {
		t.Helper()
		// The same answer whatever the reason, so a caller learns nothing about a key that is not valid.
		if code, body := status(key); code != 401 || !strings.Contains(body, "integration credential is invalid, expired or revoked") {
			t.Fatalf("%s: %d %s", step, code, body)
		}
	}
	create := func(name string) integrations.Created {
		t.Helper()
		made, e := tokens.Create(ctx, user, store, integrations.CreateRequest{ID: uuid.New(), Name: name, Scopes: []string{"products.read"}, ExpiresAt: now.Add(48 * time.Hour)})
		if e != nil {
			t.Fatal(e)
		}
		return made
	}

	// Rotated: the earlier key is refused with the very next request, the new one admitted.
	rotating := create("Rotating")
	admitted("a new key", rotating.Token)
	rotated, e := tokens.Rotate(ctx, user, store, rotating.Credential.ID, integrations.RotateRequest{ExpectedRevision: 1, ExpiresAt: now.Add(72 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	refused("the key rotated out", rotating.Token)
	admitted("the key rotated in", rotated.Token)

	// Revoked: refused with the very next request, and a revoked integration cannot be rotated back.
	revoking := create("Revoking")
	admitted("before revocation", revoking.Token)
	if e = tokens.Revoke(ctx, user, store, revoking.Credential.ID); e != nil {
		t.Fatal(e)
	}
	refused("a revoked integration's key", revoking.Token)
	if _, e = tokens.Rotate(ctx, user, store, revoking.Credential.ID, integrations.RotateRequest{ExpectedRevision: 2, ExpiresAt: now.Add(72 * time.Hour)}); !errors.Is(e, integrations.ErrConflict) {
		t.Fatalf("rotating a revoked integration: %v", e)
	}
	refused("a revoked integration's key after a rotation attempt", revoking.Token)
	admitted("another integration, after one was revoked", rotated.Token)

	// Expired: admitted until the instant of its expiry, refused from it on; rotation renews it.
	expiring := create("Expiring")
	now = now.Add(48*time.Hour - time.Second)
	admitted("a second before its expiry", expiring.Token)
	now = now.Add(time.Second)
	refused("at its expiry", expiring.Token)
	now = now.Add(24 * time.Hour)
	refused("a day after its expiry", expiring.Token)
	refused("the rotated key, after its own expiry", rotated.Token)
	renewed, e := tokens.Rotate(ctx, user, store, expiring.Credential.ID, integrations.RotateRequest{ExpectedRevision: 1, ExpiresAt: now.Add(48 * time.Hour)})
	if e != nil {
		t.Fatal(e)
	}
	refused("the expired key after renewal", expiring.Token)
	admitted("the renewed key", renewed.Token)

	// A key that never was, or is not shaped like one, is refused the same way.
	for name, key := range map[string]string{"unknown": "mq_api_" + strings.Repeat("A", 43), "truncated": renewed.Token[:49], "another prefix": "mq_app_" + renewed.Token[7:], "empty": ""} {
		refused(name, key)
	}
	// Refusals leave no receipt and spend no quota of the integration.
	var receipts int
	if e = db.QueryRow(ctx, `SELECT count(*) FROM integration_requests WHERE token_id=$1`, revoking.Credential.ID).Scan(&receipts); e != nil || receipts != 1 {
		t.Fatalf("receipts of the revoked integration: %d %v", receipts, e)
	}
}
