package markets

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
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
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/platform/pgtest"
)

const usRow = `{"id":"us","name":"US","primary":true,"active":true,"countries":["US"],"commerce":{"checkout":{"source":"inherit","values":{}}},"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]}`

const westRow = `{"id":"west","name":"West","primary":false,"active":true,"countries":["US:CA","US:OR"],"inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"custom"},"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]}`

const euRow = `{"id":"eu","name":"Europe","primary":false,"active":true,"countries":["FR"],"inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"},"currency":"EUR","currency_decimals":2,"rate":"0.9","price_adjustment_percent":0,"rounding":"none","languages":["fr_FR"]}`

// fixture is the markets routes over the real module and the test database: a store whose home country
// is the United States, with no Woo connection.
type fixture struct {
	t      *testing.T
	db     *pgxpool.Pool
	router http.Handler
	store  uuid.UUID
}

// newFixture is a store whose markets document holds rows; none when rows is "".
func newFixture(t *testing.T, rows string) *fixture {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	f := &fixture{t: t, db: db, store: pgtest.Store(t, db)}
	f.exec(`INSERT INTO commerce.store_settings ( currency, price_decimals, base_country) VALUES ( 'USD', 2, 'US')`)
	if rows != "" {
		f.exec(`INSERT INTO store_markets ( markets) VALUES ( $1)`, rows)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := chi.NewRouter()
	NewHandler(module.New(module.Deps{DB: db, Logger: logger, Audit: audit.New(audit.Deps{DB: db, Logger: logger}),
		Runtime: runtime.New(runtime.Deps{DB: db, Logger: logger})})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	f.router = router
	return f
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

// do sends a request as the fixture's store; anonymous sends it without one.
func (f *fixture) do(method, body string, anonymous ...bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1/markets", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	// The store comes from the verified identity only, never from the request.
	req.Header.Set("X-Merqa-Store", uuid.NewString())
	if len(anonymous) == 0 {
		req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), f.store))
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

// stored is the store's markets document as text; "" when it has none.
func (f *fixture) stored() string {
	f.t.Helper()
	var rows string
	if err := f.db.QueryRow(context.Background(), `SELECT COALESCE((SELECT markets::text FROM store_markets WHERE true), '')`).Scan(&rows); err != nil {
		f.t.Fatal(err)
	}
	return rows
}

func save(version, markets string) string {
	return `{"expected_version":"` + version + `","markets":[` + markets + `]}`
}

const (
	us   = `{"id":"us","name":"US","countries":["US"]}`
	west = `{"id":"west","name":"West","countries":["US:CA","US:OR"]}`
)

// CASE-API-MARKETS: the routes answer the settings with the document's version
// and whether it is still pending, take the store from the verified identity,
// map a stale version to 409 edit_conflict, and answer a list the market rules
// refuse with the rule's message.
func TestMarketsRoutes(t *testing.T) {
	f := newFixture(t, `[`+usRow+`,`+westRow+`]`)
	if rec := f.do("GET", "", true); rec.Code != 401 {
		t.Fatalf("without a store: %d %s", rec.Code, rec.Body)
	}
	if rec := f.do("PUT", save("1", us), true); rec.Code != 401 {
		t.Fatalf("a save without a store: %d %s", rec.Code, rec.Body)
	}
	rec := f.do("GET", "")
	for _, want := range []string{`"version":"1"`, `"pending":false`, `"shop_currency":"USD"`, `"source_locale":"en_US"`, `"id":"west"`, `"countries":["US:CA","US:OR"]`, `"available_domains":[]`, `"gateways":[]`, `"inert_scopes":[]`, `"conflicts":[]`,
		`"storefront":false,"storefront_id":"us"`} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("read: %d, want %s in %s", rec.Code, want, rec.Body)
		}
	}

	rec = f.do("PUT", save("1", us+`,{"id":"west","name":"West Coast","countries":["US:CA","US:OR","US:WA"]}`))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"2"`) || !strings.Contains(rec.Body.String(), `"pending":false`) || !strings.Contains(rec.Body.String(), `"name":"West Coast"`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	saved := f.stored()
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"a stale version", save("1", us+`,`+west), 409, `"code":"edit_conflict"`},
		{"the stale field", save("1", us+`,`+west), 409, `"field":"body.expected_version"`},
		{"a version that is not a number", save("4d3fca0a9b", us+`,`+west), 409, `"code":"edit_conflict"`},
		{"a paid setting in core", save("2", us+`,{"id":"west","name":"West","countries":["US:CA"],"currency":"EUR"}`), 422, `"code":"market_field_unavailable"`},
		{"no version", `{"markets":[` + us + `]}`, 422, ""},
		{"no markets", save("2", ""), 422, ""},
	} {
		if rec := f.do("PUT", tc.body); rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
	}
	// The rules' refusals are answered with their message.
	for _, tc := range []struct{ name, market, message string }{
		{"the same regions twice", `{"id":"other","name":"Overlap","countries":["US:CA","US:OR","US:WA"]}`, "Two markets cannot include exactly the same countries and regions."},
		{"an unknown state", `{"id":"other","name":"Nowhere","countries":["US:ZZ"]}`, `Market 3: unknown state or province \"US:ZZ\".`},
		{"a reserved path", `{"id":"cart","name":"Japan","countries":["JP"]}`, "cart is already a storefront path; choose another market id or language."},
	} {
		rec := f.do("PUT", save("2", us+`,{"id":"west","name":"West Coast","countries":["US:CA","US:OR","US:WA"]},`+tc.market))
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"code":"invalid_request"`) || !strings.Contains(rec.Body.String(), tc.message) {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
	}
	if rec := f.do("GET", ""); !strings.Contains(rec.Body.String(), `"version":"2"`) || strings.Contains(rec.Body.String(), `"other"`) || f.stored() != saved {
		t.Fatalf("a refused save changed the markets: %s", rec.Body)
	}

	// A market left out of a save is removed.
	if rec := f.do("PUT", save("2", us)); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"3"`) || !strings.Contains(rec.Body.String(), `"pending":false`) || strings.Contains(rec.Body.String(), `"west"`) {
		t.Fatalf("a save without West: %d %s", rec.Code, rec.Body)
	}

	// A new store reads its default markets; another store's are not touched.
	fresh := newFixture(t, "")
	if rec := fresh.do("GET", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"1"`) || !strings.Contains(rec.Body.String(), `"id":"international"`) || !strings.Contains(rec.Body.String(), `"pending":false`) {
		t.Fatalf("a new store: %d %s", rec.Code, rec.Body)
	}
	if rec := f.do("GET", ""); strings.Contains(rec.Body.String(), `"international"`) {
		t.Errorf("another store's markets: %s", rec.Body)
	}
}

// The core routes (every edition, Basic policy) save basics and answer paid
// settings with 422 market_field_unavailable, storing nothing.
func TestCoreMarketRoutesRefusePaidSettings(t *testing.T) {
	f := newFixture(t, `[`+usRow+`]`)
	before := f.stored()
	rec := f.do("PUT", save("1", us+`,{"id":"fr","name":"France","countries":["FR"],"currency":"EUR"}`))
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "market_field_unavailable") || !strings.Contains(rec.Body.String(), "currency") || f.stored() != before {
		t.Fatalf("paid field: %d %s", rec.Code, rec.Body.String())
	}
	// What a read derives may be echoed back; it is not a paid setting, and it is not stored.
	rec = f.do("PUT", save("1", `{"id":"us","name":"US","countries":["US"],"primary":true,"storefront":true,"storefront_id":"us"},{"id":"fr","name":"France","countries":["FR"],"active":false}`))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"fr"`) || strings.Contains(f.stored(), "storefront") {
		t.Fatalf("basic save: %d %s", rec.Code, rec.Body.String())
	}
}

// Includes picks countries and their states (market-inheritance.md "Sub-region
// markets"): market options carry each country's states as member codes.
func TestMarketOptionsListStates(t *testing.T) {
	f := newFixture(t, `[`+usRow+`,`+westRow+`]`)
	rec := f.do("GET", "")
	for _, want := range []string{`{"code":"US:CA","name":"California"}`, `{"code":"US:OR","name":"Oregon"}`, `{"code":"MC","name":"Monaco","states":[]}`, `"countries":["US:CA","US:OR"]`,
		`{"code":"EUR","name":"EUR","symbol":"€"}`, `{"locale":"en_US","name":"English (United States)"}`} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%d: want %s in %s", rec.Code, want, rec.Body)
		}
	}
}

// Policies and payment methods are store-wide (market-inheritance.md "Commercial
// settings and activation"): the schema names only the taxes and checkout groups,
// so any other group is refused before the edition policy or the market rules.
func TestMarketCommerceIsTaxesAndCheckoutOnly(t *testing.T) {
	f := newFixture(t, `[`+usRow+`]`)
	before := f.stored()
	put := func(commerce string) *httptest.ResponseRecorder {
		return f.do("PUT", save("1", us+`,{"id":"fr","name":"France","countries":["FR"],"commerce":`+commerce+`}`))
	}
	for _, group := range []string{"policies", "payments"} {
		rec := put(`{"` + group + `":{"source":"custom","values":{}}}`)
		if rec.Code != 422 || strings.Contains(rec.Body.String(), "market_field_unavailable") || !strings.Contains(rec.Body.String(), group) {
			t.Fatalf("%s: %d %s", group, rec.Code, rec.Body.String())
		}
	}
	// The two groups pass the schema and reach the edition policy (core: a paid field).
	rec := put(`{"taxes":{"source":"custom","values":{"display_shop":"incl"}},"checkout":{"source":"inherit","values":{}}}`)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "market_field_unavailable") || !strings.Contains(rec.Body.String(), "commerce") {
		t.Fatalf("taxes and checkout: %d %s", rec.Code, rec.Body.String())
	}
	if f.stored() != before {
		t.Fatalf("a refused save was stored")
	}
	// Reads carry the groups typed, and the store settings a market may customize.
	got := f.do("GET", "")
	for _, want := range []string{`"commerce":{"checkout":{"source":"inherit","values":{}}}`, `"commerce_options":[{"id":"taxes","label":"Duties and taxes"`, `"id":"guest"`} {
		if got.Code != 200 || !strings.Contains(got.Body.String(), want) {
			t.Fatalf("read: %d, want %s in %s", got.Code, want, got.Body.String())
		}
	}
}

func (f *fixture) readiness(auth bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/api/v1/markets/readiness", nil)
	req.Header.Set("X-Merqa-Store", uuid.NewString())
	if auth {
		req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), f.store))
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

// Readiness is one report for every storefront market of the verified store, derived from the store's
// own rows: its shipping options, tax rates and rates.
func TestMarketReadinessStoreScopeAndBatch(t *testing.T) {
	f := newFixture(t, "["+usRow+","+westRow+","+euRow+"]")
	other := &fixture{t: t, db: pgtest.IsolatedPool(t)}
	pgtest.Store(t, other.db)
	other.exec(`INSERT INTO store_markets(markets) VALUES ('[{"id":"foreign-market","primary":true}]')`)
	// Another store's shipping option serves nobody here.
	other.exec(`INSERT INTO shipping_options ( market_id, position, enabled, title, rates) VALUES ( 'us', 1, true, 'Theirs', '[{"type":"flat"}]')`)
	if rec := f.readiness(false); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	rec := f.readiness(true)
	for _, want := range []string{`"inventory_known":true`, `"market_id":"us"`, `"market_id":"eu"`, `"code":"currency_rate","state":"ok"`, `"code":"tax_rates","state":"warning","countries":["FR"]`,
		`"code":"shipping_options","state":"blocking","countries":["US"],"source_market_ids":["us","west"]`, `"code":"shipping_options","state":"blocking","countries":["FR"],"source_market_ids":["us"]`,
		`"code":"payment_currency","state":"blocking"`} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("want %s, got %d %s", want, rec.Code, rec.Body)
		}
	}
	if strings.Contains(rec.Body.String(), "foreign-market") || strings.Contains(rec.Body.String(), `"market_id":"west"`) || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("unexpected market or caching: %s %v", rec.Body, rec.Header())
	}

	// A flat rate at Store default ships the whole country but the states West customizes: a warning there,
	// and France, which follows Store default, is served.
	f.exec(`INSERT INTO shipping_options ( market_id, position, enabled, title, rates) VALUES ( 'us', 1, true, 'Standard', '[{"type":"flat"}]')`)
	rec = f.readiness(true)
	for _, want := range []string{`"code":"shipping_options","state":"warning","source_market_ids":["west"]`, `{"code":"shipping_options","state":"ok"}`} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("want %s, got %d %s", want, rec.Code, rec.Body)
		}
	}
}

// The storefront route check reads the directory derived at the store's current revision, and a document
// the rules cannot read leaves every fact derived from it unknown.
func TestMarketReadinessFollowsTheAppliedRuntime(t *testing.T) {
	f := newFixture(t, "["+usRow+"]")
	unknown := func(rec *httptest.ResponseRecorder) int {
		return strings.Count(rec.Body.String(), `"state":"unknown"`)
	}
	// No directory was derived yet: only the route is unknown.
	rec := f.readiness(true)
	if rec.Code != 200 || unknown(rec) != 1 || !strings.Contains(rec.Body.String(), `"market_id":"us"`) || !strings.Contains(rec.Body.String(), `"code":"storefront_route","state":"unknown"`) ||
		!strings.Contains(rec.Body.String(), `"code":"theme_translations","state":"ok"`) {
		t.Fatalf("before any apply: %d %s", rec.Code, rec.Body)
	}
	// The directory of the current revision, and a host to serve it.
	f.exec(`INSERT INTO store_runtime ( revision, directory_revision, directory) VALUES ( 7, 7, '{"markets":[{"id":"us","primary":true,"languages":["en_US"],"paths":[{"locale":"en_US","prefix":""}]}]}')`)
	f.exec(`INSERT INTO domains (host, kind) VALUES ($1, 'platform')`, f.store.String()+".test")
	if rec := f.readiness(true); rec.Code != 200 || unknown(rec) != 0 || !strings.Contains(rec.Body.String(), `"code":"storefront_route","state":"ok"`) {
		t.Fatalf("an applied runtime: %d %s", rec.Code, rec.Body)
	}
	// The revision moved on and was not applied yet: the stored directory says nothing of it.
	f.exec(`UPDATE store_runtime SET revision = 8 WHERE true`)
	if rec := f.readiness(true); rec.Code != 200 || unknown(rec) != 1 || !strings.Contains(rec.Body.String(), `"code":"storefront_route","state":"unknown"`) {
		t.Fatalf("a stale directory: %d %s", rec.Code, rec.Body)
	}

	// A document the rules cannot read: its markets are listed, and every check is unknown.
	f.exec(`UPDATE store_markets SET markets = '[{"id":"us","name":"US","primary":true,"countries":["US"],"mystery":true}]' WHERE true`)
	if rec := f.readiness(true); rec.Code != 200 || unknown(rec) != 6 || !strings.Contains(rec.Body.String(), `"inventory_known":true`) || !strings.Contains(rec.Body.String(), `"market_id":"us"`) {
		t.Fatalf("an unreadable document: %d %s", rec.Code, rec.Body)
	}
}

// A store that never opened the markets editor has no document: readiness answers for the Store default
// its settings describe, and writes none.
func TestMarketReadinessOfAStoreWithoutADocument(t *testing.T) {
	f := newFixture(t, "")
	rec := f.readiness(true)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"inventory_known":true`) || !strings.Contains(rec.Body.String(), `"market_id":"us","name":"United States"`) || strings.Count(rec.Body.String(), `"market_id"`) != 1 {
		t.Fatalf("a store without a document: %d %s", rec.Code, rec.Body)
	}
	if f.stored() != "" {
		t.Fatalf("a readiness read stored markets: %s", f.stored())
	}
}

func TestWithdrawalMarketRoutes(t *testing.T) {
	f := newFixture(t, `[`+usRow+`]`)
	enabled := strings.TrimSuffix(us, "}") + `,"withdrawal_enabled":true}`
	for _, response := range []*httptest.ResponseRecorder{f.do("PUT", save("1", enabled)), f.do("PUT", save("2", us)), f.do("GET", "")} {
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"withdrawal_enabled":true`) {
			t.Fatalf("%d %s", response.Code, response.Body)
		}
	}
	// The Storefront's directory reads the choice with its source.
	if stored := f.stored(); !strings.Contains(stored, `"withdrawal_source": "custom"`) || !strings.Contains(stored, `"withdrawal_enabled": true`) {
		t.Fatalf("stored choice: %s", stored)
	}
}

func TestMarketWithdrawalSourceRoundTrip(t *testing.T) {
	f := newFixture(t, `[`+usRow+`]`)
	state := func(r *httptest.ResponseRecorder, source string, value bool) {
		t.Helper()
		var body struct {
			Data struct {
				Markets []struct {
					Source string `json:"withdrawal_source"`
					Value  bool   `json:"withdrawal_enabled"`
				}
			}
		}
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || r.Code != 200 || len(body.Data.Markets) != 1 || body.Data.Markets[0].Source != source || body.Data.Markets[0].Value != value {
			t.Fatalf("%s", r.Body.String())
		}
	}
	state(f.do("GET", ""), "inherit", false)
	put := func(v, fields string) *httptest.ResponseRecorder {
		return f.do("PUT", save(v, strings.TrimSuffix(us, "}")+","+fields+"}"))
	}
	state(put("1", `"withdrawal_enabled":false`), "inherit", false)
	state(put("2", `"withdrawal_source":"custom","withdrawal_enabled":false`), "custom", false)
	state(put("3", `"withdrawal_source":"inherit"`), "inherit", false)
	if strings.Contains(f.stored(), "withdrawal") {
		t.Fatalf("an inherited choice is stored: %s", f.stored())
	}
	state(put("4", `"withdrawal_enabled":true`), "custom", true)
}

func TestStoreScopedCheckoutButtonRoundTrip(t *testing.T) {
	first := newFixture(t, "["+usRow+"]")
	other := newFixture(t, "["+usRow+"]")
	// The effective button is resolved for display and ignored on write.
	withButton := strings.TrimSuffix(us, "}") + `,"checkout_button":{"enabled":true,"labels":{"de_AT":"Kaufen"}},"effective_checkout_button":{"enabled":false,"labels":{"de_AT":"Echo"}}}`
	for _, rec := range []*httptest.ResponseRecorder{first.do("PUT", save("1", withButton)), first.do("PUT", save("2", us)), first.do("GET", "")} {
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"checkout_button":{"enabled":true,"labels":{"de_AT":"Kaufen"}}`) || strings.Contains(rec.Body.String(), "Echo") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	if stored := first.stored(); !strings.Contains(stored, "Kaufen") || strings.Contains(stored, "effective_checkout_button") {
		t.Fatalf("stored button: %s", stored)
	}
	if rec := other.do("GET", ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "Kaufen") {
		t.Fatalf("foreign setting: %d %s", rec.Code, rec.Body)
	}
}

func TestCombinedMarketDefaultsRoundTrip(t *testing.T) {
	f := newFixture(t, "["+usRow+"]")
	row := strings.TrimSuffix(us, "}") + `,"withdrawal_source":"inherit","effective_unit_price":true,"effective_tax_shipping_notice":true,"effective_delivery_time":true,"effective_lowest_prior_price":true,"effective_checkout_button":{"enabled":true},"effective_checkout_policies":{"show_summary":true},"effective_confirmation_policies":{"default":{"terms":"text"}}}`
	r := f.do("PUT", save("1", row))
	if r.Code != 200 {
		t.Fatalf("echoing defaults: %d %s", r.Code, r.Body)
	}
	stored := f.stored()
	for _, key := range []string{"show_unit_price", "show_tax_shipping_notice", "show_delivery_time", "show_lowest_prior_price", "effective_", "withdrawal", "checkout_button", "checkout_policies", "confirmation_policies"} {
		if strings.Contains(stored, key) {
			t.Fatalf("echo pinned %s in %s", key, stored)
		}
	}
}
