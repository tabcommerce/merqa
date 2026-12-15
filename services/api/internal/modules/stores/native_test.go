package stores

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"tabcommerce.io/platform/pgtest"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/domain/commerce/nativesource"
)

// A store is complete without a site: it is created, read, renamed, configured, protected and asked
// about its connection with no woo_connections row. The service has no client for any site (Deps
// holds a database and a key), so nothing here could call one; the row counts prove none is written.
func TestStoreSettingsNeedNoWooConnection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	connections := func(id uuid.UUID) int {
		t.Helper()
		var n int
		if err := f.pool.QueryRow(ctx, `SELECT (to_regclass('woo_connections') IS NOT NULL)::int`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	store, err := f.svc.Create(ctx, f.user, "Native shop")
	if err != nil {
		t.Fatal(err)
	}
	if connections(store.ID) != 0 {
		t.Fatal("creating a store wrote a site connection")
	}
	got, err := f.svc.Get(ctx, store.ID)
	if err != nil || got.ID != store.ID || got.Name != "Native shop" || len(got.Domains) != 1 {
		t.Fatalf("read: %+v %v", got, err)
	}
	if got, err = f.svc.Rename(ctx, store.ID, " Native shop & co "); err != nil || got.Name != "Native shop & co" {
		t.Fatalf("rename: %+v %v", got, err)
	}

	// Shop facts before any setting is saved are the defaults the settings form shows.
	shop, err := f.svc.Shop(ctx, store.ID)
	want := Shop{Name: "Native shop & co", Currency: "USD", CurrencySymbol: "$", PriceDecimals: 2, WeightUnit: "kg", DimensionUnit: "cm", Timezone: "UTC"}
	if err != nil || shop != want {
		t.Fatalf("default shop facts: %+v %v", shop, err)
	}
	// They follow the store's own settings row.
	if _, err = f.pool.Exec(ctx, `INSERT INTO commerce.store_settings(currency,price_decimals,weight_unit,dimension_unit,base_country,checkout_settings)
 VALUES('EUR',3,'lbs','in','DE','{"general":{"timezone":"Europe/Berlin"}}')`); err != nil {
		t.Fatal(err)
	}
	shop, err = f.svc.Shop(ctx, store.ID)
	want = Shop{Name: "Native shop & co", Currency: "EUR", CurrencySymbol: "€", PriceDecimals: 3, WeightUnit: "lbs", DimensionUnit: "in", Timezone: "Europe/Berlin"}
	if err != nil || shop != want {
		t.Fatalf("saved shop facts: %+v %v", shop, err)
	}

	// Inventory settings are the store's own row; the other settings stay as they were.
	locked := func() bool {
		t.Helper()
		var v bool
		if err := f.pool.QueryRow(ctx, `SELECT COALESCE(inventory_locked,false) FROM commerce.store_settings WHERE true`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	policy, err := f.svc.UpdateInventorySettings(ctx, store.ID, true)
	if err != nil || !policy.ReadOnly || !locked() {
		t.Fatalf("lock inventory: %+v %v", policy, err)
	}
	want.Inventory.ReadOnly = true
	if shop, err = f.svc.Shop(ctx, store.ID); err != nil || shop != want {
		t.Fatalf("shop after the inventory lock: %+v %v", shop, err)
	}
	if policy, err = f.svc.UpdateInventorySettings(ctx, store.ID, false); err != nil || policy.ReadOnly || locked() {
		t.Fatalf("unlock inventory: %+v %v", policy, err)
	}

	// The storefront password is saved and read back.
	password, err := f.svc.Password(ctx, store.ID)
	if err != nil || !password.Enabled || password.Password == "" || password.CanDisable == nil || !*password.CanDisable {
		t.Fatalf("a new store is protected and may open without a site: %+v %v", password, err)
	}
	actor := audit.Actor{StoreID: store.ID, UserID: f.user}
	saved, err := f.svc.SavePassword(ctx, actor, PasswordInput{Enabled: true, Password: "let-me-in", Message: "Opening soon", Version: password.Version})
	if err != nil || saved.Password != "let-me-in" || saved.Version == password.Version {
		t.Fatalf("save password: %+v %v", saved, err)
	}
	read, err := f.svc.Password(ctx, store.ID)
	if err != nil || !read.Enabled || read.Password != "let-me-in" || read.Message != "Opening soon" || read.Version != saved.Version {
		t.Fatalf("read password: %+v %v", read, err)
	}
	open, err := f.svc.SavePassword(ctx, actor, PasswordInput{AcknowledgedOrderEmailReason: read.OrderEmail.Reason, Enabled: false, Password: "let-me-in", Version: read.Version})
	if err != nil || open.Enabled {
		t.Fatalf("open the storefront: %+v %v", open, err)
	}

	if connections(store.ID) != 0 {
		t.Fatal("a store operation wrote a site connection")
	}
}

// A stale connection row left from before changes nothing: the store answers from its own settings.
func TestLeftoverWooConnectionIsIgnored(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store := createdStore(t, f, "Moved in")
	shop, err := f.svc.Shop(ctx, store.ID)
	if err != nil || shop.Name != "Moved in" || shop.Currency != "USD" {
		t.Fatalf("shop: %+v %v", shop, err)
	}
	f.svc.deps.PrepareThemeExport = func(context.Context, uuid.UUID) (ThemeArchive, error) { return fixedArchive("themes"), nil }
	for name, body := range exportMembers(t, f.svc, store.ID) {
		if strings.Contains(string(body), "old-site.example") || strings.Contains(string(body), "leftover") {
			t.Fatalf("export read the connection into %s", name)
		}
	}
}

func TestShopFactsOfAnUnknownStore(t *testing.T) {
	s := New(Deps{DB: pgtest.PristinePool(t)})
	if _, err := s.Shop(t.Context(), uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("shop: %v", err)
	}
	if _, err := s.PublicShop(t.Context(), uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("public shop: %v", err)
	}
}

func TestCurrencySymbol(t *testing.T) {
	for code, want := range map[string]string{"USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥", "CHF": "CHF", "": "", "nope": "nope"} {
		if got := currencySymbol(code); got != want {
			t.Errorf("currencySymbol(%q) = %q, want %q", code, got, want)
		}
	}
}

// What an integration reads about the shop comes from the store's settings and its stock locations.
func TestPublicShopIsNative(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	store := createdStore(t, f, "Public facts")
	shop, err := f.svc.PublicShop(ctx, store.ID)
	if err != nil || shop != (PublicShop{Name: "Public facts", Currency: "USD", PriceDecimals: 2, Timezone: "UTC", WeightUnit: "kg"}) {
		t.Fatalf("defaults: %+v %v", shop, err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO commerce.store_settings(currency,price_decimals,weight_unit,base_country,checkout_settings) VALUES('JPY',0,'g','JP','{"general":{"timezone":"Asia/Tokyo"}}')`, []any{}},
	} {
		if _, err := f.pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	want := PublicShop{Name: "Public facts", Currency: "JPY", PriceDecimals: 0, Timezone: "Asia/Tokyo", WeightUnit: "g", Country: "JP"}
	if shop, err = f.svc.PublicShop(ctx, store.ID); err != nil || shop != want {
		t.Fatalf("settings without a location of its own: %+v %v", shop, err)
	}
	if _, err = f.pool.Exec(ctx, `INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(7,1,'KR')`); err != nil {
		t.Fatal(err)
	}
	want.ShipFromCountry = "KR"
	if shop, err = f.svc.PublicShop(ctx, store.ID); err != nil || shop != want {
		t.Fatalf("ship-from: %+v %v", shop, err)
	}
}

// Checkout readiness is the store's bound payment accounts.
func TestGatewaysComeFromSelectedPaymentGrants(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	store := createdStore(t, f, "Payments")
	for _, row := range []struct{ provider, mode, key, selection string }{{"stripe", "test", "pk_test_123", "selected"}, {"paypal", "live", "", "disabled"}} {
		_, err := f.pool.Exec(ctx, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,checkout_publishable_key,checkout_selection) VALUES($1,$2,1,encode(sha256(convert_to('native:' || $3::text,'UTF8')),'hex'),'original','sealed',$4,$5)`, row.provider, row.mode, store.ID.String(), row.key, row.selection)
		if err != nil {
			t.Fatal(err)
		}
	}
	ready, err := f.svc.Gateways(ctx, store.ID)
	if err != nil || !ready.Ready || len(ready.Gateways) != 2 || ready.Gateways[0].Enabled || !ready.Gateways[1].Enabled || ready.Gateways[1].ID != "stripe_test" {
		t.Fatal(ready, err)
	}
}

// A payment account is bound to the store's own source and to the HTTPS host shoppers pay on.
func TestPaymentEnrollmentSourceIsTheStoreItself(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	store := createdStore(t, f, "Enrollment")
	// The fixture's platform origin is plain HTTP with a port: nothing to bind a payment account to.
	if _, _, err := f.svc.PaymentEnrollmentSource(ctx, store.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an HTTP storefront: %v", err)
	}
	host := "pay-" + store.ID.String()[:8] + ".customer.example"
	for _, q := range []string{
		`UPDATE domains SET is_primary=false `,
		`INSERT INTO domains(host,kind,is_primary) VALUES('` + host + `','custom',true)`,
	} {
		if _, err := f.pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	source, got, err := f.svc.PaymentEnrollmentSource(ctx, store.ID)
	if err != nil || got != host || source != hex.EncodeToString(nativesource.OriginKey(store.ID)) || len(source) != 64 {
		t.Fatalf("source=%q host=%q err=%v", source, got, err)
	}
	if _, _, err = New(Deps{DB: pgtest.PristinePool(t)}).PaymentEnrollmentSource(ctx, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown store: %v", err)
	}
}
