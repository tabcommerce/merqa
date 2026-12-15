package stores

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	module "tabcommerce.io/api/internal/modules/stores"
	"tabcommerce.io/platform/pgtest"
)

// nativeRoutes serves every stores route from a service that has PostgreSQL and nothing else: there is
// no site, key or client it could reach.
type nativeRoutes struct {
	db     *pgxpool.Pool
	router *chi.Mux
	user   uuid.UUID
}

func newNativeRoutes(t *testing.T) *nativeRoutes {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	n := &nativeRoutes{db: db, router: chi.NewRouter(), user: uuid.New()}
	if _, err := db.Exec(t.Context(), `INSERT INTO users(id,email,name,password_hash) VALUES($1,$2,'Owner','fixture')`, n.user, n.user.String()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM users WHERE id=$1`, n.user)
	})
	origin, err := module.ParseOrigin("http://{handle}.r" + strings.ReplaceAll(n.user.String(), "-", "")[:10] + ".test:8081")
	if err != nil {
		t.Fatal(err)
	}
	service := module.New(module.Deps{DB: db, Origin: origin, InstallTheme: func(context.Context, uuid.UUID) error { return nil }})
	NewHandler(service).Register(humachi.New(n.router, huma.DefaultConfig("test", "1")))
	return n
}

// call sends one request as the owner in store; uuid.Nil sends it without an identity.
func (n *nativeRoutes) call(method, path, body string, store uuid.UUID) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if store != uuid.Nil {
		req = req.WithContext(identity.WithStore(req.Context(), n.user, store))
	}
	w := httptest.NewRecorder()
	n.router.ServeHTTP(w, req)
	return w
}

func data[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	return out.Data
}

func answersError(w *httptest.ResponseRecorder, status int, code string) bool {
	return w.Code == status && strings.Contains(w.Body.String(), `"`+code+`"`)
}

func TestStandaloneStoreHasNoConnectionRoutes(t *testing.T) {
	n := newNativeRoutes(t)
	selected := pgtest.Store(t, n.db)

	w := n.call(http.MethodPost, "/api/v1/stores", `{"name":"Route shop"}`, selected)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	created := data[createdStore](t, w)
	if created.Store.Name != "Route shop" || len(created.Store.Domains) != 1 {
		t.Fatalf("created: %+v", created)
	}
	if strings.Contains(w.Body.String(), "ignored.example") {
		t.Fatalf("the site address was kept: %s", w.Body)
	}
	id := created.Store.ID
	var connections int
	if err := n.db.QueryRow(t.Context(), `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("connection rows=%d %v", connections, err)
	}

	w = n.call(http.MethodGet, "/api/v1/store", "", id)
	var raw struct {
		Data struct {
			Connection map[string]any `json:"connection"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || w.Code != 200 {
		t.Fatalf("read: %d %s %v", w.Code, w.Body, err)
	}
	if raw.Data.Connection != nil {
		t.Fatalf("obsolete connection field: %+v", raw.Data.Connection)
	}
	if got := data[Store](t, w); got.ID != id {
		t.Fatal(got)
	}
	w = n.call(http.MethodPatch, "/api/v1/store", `{"name":"Renamed shop"}`, id)
	if got := data[Store](t, w); w.Code != 200 || got.Name != "Renamed shop" {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}

	for _, path := range []string{"/api/v1/store/connection", "/api/v1/store/connection/check", "/api/v1/store/connection/keys/rotate"} {
		if got := n.call(http.MethodPost, path, "{}", id); got.Code != http.StatusNotFound {
			t.Fatalf("retired %s returned %d", path, got.Code)
		}
	}
	if got := n.call(http.MethodGet, "/api/v1/store", "", uuid.Nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous store read: %d", got.Code)
	}
	if err := n.db.QueryRow(t.Context(), `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&connections); err != nil || connections != 0 {
		t.Fatalf("connection rows=%d %v", connections, err)
	}
}

// The shop and its inventory switch are the selected store's own settings.
func TestShopAndInventoryRoutesUseStoreSettings(t *testing.T) {
	n := newNativeRoutes(t)
	peer := newNativeRoutes(t)
	a, b := pgtest.Store(t, n.db), pgtest.Store(t, peer.db)
	if _, err := n.db.Exec(t.Context(), `INSERT INTO commerce.store_settings(currency,price_decimals,weight_unit,dimension_unit,checkout_settings)
 VALUES('GBP',2,'oz','in','{"general":{"timezone":"Europe/London"}}')`); err != nil {
		t.Fatal(err)
	}
	w := n.call(http.MethodGet, "/api/v1/store/shop", "", a)
	shop := data[Shop](t, w)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || shop.Currency != "GBP" || shop.CurrencySymbol != "£" || shop.PriceDecimals != 2 ||
		shop.WeightUnit != "oz" || shop.DimensionUnit != "in" || shop.Timezone != "Europe/London" || shop.AdminURL != "" || shop.Inventory == nil || shop.Inventory.ReadOnly {
		t.Fatalf("shop: %d %s", w.Code, w.Body)
	}
	if w = n.call(http.MethodGet, "/api/v1/store/shop", "", uuid.Nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous shop: %d %s", w.Code, w.Body)
	}
	if w = newNativeRoutes(t).call(http.MethodGet, "/api/v1/store/shop", "", uuid.New()); !answersError(w, http.StatusNotFound, "store_not_found") {
		t.Fatalf("unknown store: %d %s", w.Code, w.Body)
	}

	if w = n.call(http.MethodPut, "/api/v1/store/inventory", `{"read_only":true}`, uuid.Nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous inventory: %d %s", w.Code, w.Body)
	}
	if w = n.call(http.MethodPut, "/api/v1/store/inventory", `{"read_only":"yes"}`, a); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid inventory setting: %d %s", w.Code, w.Body)
	}
	w = n.call(http.MethodPut, "/api/v1/store/inventory", `{"read_only":true}`, a)
	if saved := data[ShopInventoryPolicy](t, w); w.Code != 200 || !saved.ReadOnly || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("lock: %d %s", w.Code, w.Body)
	}
	if shop = data[Shop](t, n.call(http.MethodGet, "/api/v1/store/shop", "", a)); shop.Inventory == nil || !shop.Inventory.ReadOnly || shop.Currency != "GBP" {
		t.Fatalf("shop after the lock: %+v", shop)
	}
	// The neighbour, which never saved a setting, is untouched and shows the defaults.
	shop = data[Shop](t, peer.call(http.MethodGet, "/api/v1/store/shop", "", b))
	if shop.Inventory == nil || shop.Inventory.ReadOnly || shop.Currency != "USD" || shop.CurrencySymbol != "$" || shop.Timezone != "UTC" {
		t.Fatalf("neighbouring shop: %+v", shop)
	}
	// A store with no settings row yet gets one from the switch alone.
	w = peer.call(http.MethodPut, "/api/v1/store/inventory", `{"read_only":true}`, b)
	if saved := data[ShopInventoryPolicy](t, w); w.Code != 200 || !saved.ReadOnly {
		t.Fatalf("first setting: %d %s", w.Code, w.Body)
	}
	w = n.call(http.MethodPut, "/api/v1/store/inventory", `{"read_only":false}`, a)
	if saved := data[ShopInventoryPolicy](t, w); w.Code != 200 || saved.ReadOnly {
		t.Fatalf("unlock: %d %s", w.Code, w.Body)
	}
	if shop = data[Shop](t, peer.call(http.MethodGet, "/api/v1/store/shop", "", b)); shop.Inventory == nil || !shop.Inventory.ReadOnly {
		t.Fatalf("unlocking one store unlocked another: %+v", shop)
	}
}

// The reports that used to come from a connected site keep their routes: the readiness scan carries the
// platform's own checks, gateways are the bound payment accounts, and the site probe says there is no site.
func TestSiteReportRoutesWithoutASite(t *testing.T) {
	n := newNativeRoutes(t)
	peer := newNativeRoutes(t)
	store := pgtest.Store(t, n.db)

	w := n.call(http.MethodPost, "/api/v1/store/scan", "", store)
	report := data[ScanReport](t, w)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || report.SchemaVersion != 1 || report.StoreID != store.String() || report.ScannedAt == "" ||
		report.Verdict != "warning" || len(report.Checks) != 1 || report.Checks[0].ID != "order_email" || report.Checks[0].Status != "warning" || report.Checks[0].Detail == "" ||
		report.Changes != nil || report.SourcePerformance != nil {
		t.Fatalf("scan: %d %s", w.Code, w.Body)
	}
	for _, empty := range []string{`"plugins":[]`, `"hooks":[]`, `"gateways":[]`, `"types":[]`} {
		if !strings.Contains(w.Body.String(), empty) {
			t.Fatalf("scan lacks %s: %s", empty, w.Body)
		}
	}

	w = n.call(http.MethodGet, "/api/v1/store/gateways", "", store)
	if got := data[module.GatewayReadiness](t, w); w.Code != 200 || got.Ready || got.Stale || got.WooPayments || !strings.Contains(w.Body.String(), `"gateways":[]`) {
		t.Fatalf("no payment account: %d %s", w.Code, w.Body)
	}
	for _, account := range []struct {
		db       *pgxpool.Pool
		provider string
	}{{n.db, "stripe"}, {peer.db, "paypal"}} {
		_, err := account.db.Exec(t.Context(), `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,checkout_selection)
			VALUES($1,'live',1,'native-test','merchant','sealed','selected')`, account.provider)
		if err != nil {
			t.Fatal(err)
		}
	}
	w = n.call(http.MethodGet, "/api/v1/store/gateways", "", store)
	got := data[module.GatewayReadiness](t, w)
	if w.Code != 200 || !got.Ready || len(got.Gateways) != 1 || got.Gateways[0] != (module.Gateway{ID: "stripe", Title: "Stripe", Enabled: true, Supported: true}) || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("bound account: %d %s", w.Code, w.Body)
	}

	if w = n.call(http.MethodGet, "/api/v1/store/performance", "", store); !answersError(w, http.StatusServiceUnavailable, "woo_not_connected") {
		t.Fatalf("site probe: %d %s", w.Code, w.Body)
	}
	for _, r := range [][2]string{{http.MethodPost, "/api/v1/store/scan"}, {http.MethodGet, "/api/v1/store/gateways"}, {http.MethodGet, "/api/v1/store/performance"}} {
		if w = n.call(r[0], r[1], "", uuid.Nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s: %d %s", r[0], r[1], w.Code, w.Body)
		}
	}
}
