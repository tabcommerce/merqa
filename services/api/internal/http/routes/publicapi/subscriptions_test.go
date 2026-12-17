package publicapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/api/internal/http/openapi"
	"tabcommerce.io/api/internal/http/routes/publicapi"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/customers"
	"tabcommerce.io/api/internal/modules/discounts"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/api/internal/modules/products"
	"tabcommerce.io/api/internal/modules/purchases"
	"tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/api/internal/modules/subscriptions"
	"tabcommerce.io/platform/pgtest"
)

// restrictedHarness wires the restricted order and subscription reads against a fake Bridge.
func restrictedHarness(t *testing.T) *publicHarness {
	t.Helper()
	db := pgtest.Pool(t)
	ctx := context.Background()
	h := &publicHarness{t: t, db: db, store: pgtest.Store(t, db), user: uuid.New()}
	if _, e := db.Exec(ctx, `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'API owner','test')`, h.user, h.user.String()+"@example.test"); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Exec(ctx, `DELETE FROM users WHERE id=$1`, h.user) })
	if _, e := db.Exec(ctx, `INSERT INTO memberships(user_id,role) VALUES($1,'owner')`, h.user); e != nil {
		t.Fatal(e)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h.tokens = integrations.New(integrations.Deps{DB: db, Now: time.Now, Logger: logger})
	log := audit.New(audit.Deps{DB: db, Logger: logger})
	shop := func(context.Context, uuid.UUID) (stores.PublicShop, error) { return stores.PublicShop{}, nil }
	h.router = chi.NewRouter()
	publicapi.NewHandler(h.tokens, products.New(products.Deps{DB: db, Audit: log}), nil, discounts.New(discounts.Deps{Audit: log}), shop).
		WithOrders(orders.New(orders.Deps{DB: db, Audit: log})).
		WithSubscriptions(subscriptions.New(db)).WithPurchases(purchases.New(db)).
		WithCustomers(customers.New(customers.Deps{DB: db, Audit: log, IDs: testCustomerIDs})).
		Register(openapi.NewPublicAPI(h.router, "development", logger))
	return h
}

// testCustomerIDs keys the harness's customer ids.
var testCustomerIDs = func() *customers.IDs {
	ids, err := customers.NewIDs(customers.IDKey("test"))
	if err != nil {
		panic(err)
	}
	return ids
}()

// TestPublicSubscriptionNeedsItsRestrictedScope: newsletter consent is readable by a credential
// granted subscriptions.read, and the answer is the consent record only.
func TestPublicSubscriptionNeedsItsRestrictedScope(t *testing.T) {
	h := restrictedHarness(t)
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.customers(id,email) VALUES (77,'fan@example.test')`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// An integration's key holding the scope reads consent like an installation's token.
	granted, err := h.tokens.Create(ctx, h.user, h.store, integrations.CreateRequest{ID: uuid.New(), Name: "Owner", Scopes: []string{"subscriptions.read"}, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if err != nil {
		t.Fatalf("an integration with subscriptions.read: %v", err)
	}
	if w := h.call("GET", "/subscriptions/77", "", granted.Token); w.Code != 200 {
		t.Fatalf("an integration's key with subscriptions.read: %d %s", w.Code, w.Body.String())
	}
	owner, err := h.tokens.Create(ctx, h.user, h.store, integrations.CreateRequest{ID: uuid.New(), Name: "Every owner scope", Scopes: integrations.Scopes, ExpiresAt: time.Now().Add(48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if w := h.call("GET", "/subscriptions/77", "", owner.Token); w.Code != 403 {
		t.Fatalf("owner credential read consent: %d %s", w.Code, w.Body.String())
	}
	orderOnly := h.token("orders.read")
	if w := h.call("GET", "/subscriptions/77", "", orderOnly); w.Code != 403 {
		t.Fatalf("orders.read installation read consent: %d", w.Code)
	}
	tok := h.token("subscriptions.read")
	w := h.call("GET", "/subscriptions/77", "", tok)
	if w.Code != 200 {
		t.Fatalf("GET /subscriptions/77: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.Data["email"] != "fan@example.test" || got.Data["state"] != "unsubscribed" || got.Data["confirmed_at"] != float64(0) || got.Data["consented_at"] != float64(0) {
		t.Fatalf("subscription answer: %v", got.Data)
	}
	if strings.Contains(w.Body.String(), "must-not-leak") || len(got.Data) != 6 {
		t.Fatalf("subscription answer carries more than the consent record: %s", w.Body.String())
	}
	if w := h.call("GET", "/subscriptions/78", "", tok); w.Code != 404 {
		t.Fatalf("unknown subscription: %d %s", w.Code, w.Body.String())
	}
	if w := h.call("GET", "/subscriptions/0", "", tok); w.Code != 422 && w.Code != 400 {
		t.Fatalf("invalid subscription ID: %d", w.Code)
	}
}

func TestPurchaseContractsAreNotNewsletterConsent(t *testing.T) {
	h := restrictedHarness(t)
	path := "/purchase-contracts/" + uuid.NewString()
	for scope, want := range map[string]int{"subscriptions.read": 403, "orders.read": 403, "purchase_contracts.read": 404} {
		if w := h.call("GET", path, "", h.token(scope)); w.Code != want {
			t.Errorf("%s: %d %s", scope, w.Code, w.Body.String())
		}
	}
}
