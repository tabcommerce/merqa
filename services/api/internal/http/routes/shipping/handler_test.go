package shipping

import (
	"context"
	"encoding/json"
	"fmt"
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
	"tabcommerce.io/api/internal/modules/runtime"
	module "tabcommerce.io/api/internal/modules/shipping"
	"tabcommerce.io/platform/pgtest"
)

const option = `{"expected_version":"0","idempotency_key":"shipping-intent-0001","market_id":"us","enabled":true,"title":"Standard","rates":[{"id":"base","type":"flat","cost":"5","bands":[],"transit_time":{"minimum":3,"maximum":5},"delivery_details":"","collections":[],"locations":[]}]}`

// router is the shipping routes over the real module and the test database. The
// store is its own rows only: it sells in USD from the United States, ships to
// the United States and Canada, has Store default with its own shipping and
// Canada following it, and one stock location.
func router(t *testing.T) (http.Handler, uuid.UUID, *pgxpool.Pool) {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(context.Background(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.store_settings ( currency, price_decimals, weight_unit, base_country, checkout_settings)
		VALUES ( 'USD', 2, 'kg', 'US', '{"general":{"ship_to":"specific","ship_countries":"[\"US\",\"CA\"]"}}')`)
	exec(`INSERT INTO store_markets ( markets) VALUES ( $1)`,
		`[{"id":"us","name":"United States","primary":true,"countries":["US"]},{"id":"ca","name":"Canada","primary":false,"countries":["CA"],"inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"}}]`)
	exec(`INSERT INTO commerce.stock_locations ( location_id, rank, country_code) VALUES ( 3, 1, 'US')`)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := module.New(module.Deps{DB: db, Logger: logger, Record: audit.New(audit.Deps{DB: db, Logger: logger}).Record,
		Runtime: runtime.New(runtime.Deps{DB: db, Logger: logger})})
	r := chi.NewRouter()
	NewHandler(service).Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	return r, store, db
}

func request(r http.Handler, store uuid.UUID, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	// The store comes from the verified identity only, never from the request.
	req.Header.Set("X-Merqa-Store", uuid.NewString())
	if store != uuid.Nil {
		req = req.WithContext(identity.WithStore(req.Context(), uuid.New(), store))
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// CASE-API-SHIPPING: the routes answer the snapshot, take the store from the
// verified identity, and map rule refusals to 422, conflicts to 409 and
// unknown markets or options to 404.
func TestShippingRoutes(t *testing.T) {
	r, store, _ := router(t)
	if w := request(r, uuid.Nil, "GET", "/api/v1/shipping", ""); w.Code != 401 {
		t.Fatalf("without a store: %d %s", w.Code, w.Body)
	}
	if w := request(r, uuid.Nil, "POST", "/api/v1/shipping/save-option", option); w.Code != 401 {
		t.Fatalf("a change without a store: %d %s", w.Code, w.Body)
	}
	w := request(r, store, "GET", "/api/v1/shipping", "")
	if w.Code != 200 {
		t.Fatalf("snapshot: %d %s", w.Code, w.Body)
	}
	for _, want := range []string{`"version":"0"`, `"pending":false`, `"options":[]`, `"currency":"USD"`, `"decimals":2`, `"weight_unit":"kg"`, `{"code":"US","name":"United States","states":[]}`, `"base_country":"US"`,
		`"shipping_countries":["US","CA"]`, `"source_id":"us"`, `"shipping":"inherit"`, `"countries":["US"]`, `"fulfills_online":true`, `"pickup_enabled":false`,
		`"pickup":{"state":"not_installed","reason":null,"provider_name":"","carriers":[],"limits_narrowed":false,"state_tax_countries":[],"state_tax_anywhere":false}`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("snapshot lacks %s: %s", want, w.Body)
		}
	}
	for _, gone := range []string{"conflicts", "migration", "editable", `"provider":`, "unavailable_reason", `"method"`, "bridge_update_required"} {
		if strings.Contains(w.Body.String(), gone) {
			t.Errorf("snapshot still has %s: %s", gone, w.Body)
		}
	}

	w = request(r, store, "POST", "/api/v1/shipping/save-option", option)
	var saved struct {
		Data struct {
			Version string `json:"version"`
			Pending bool   `json:"pending"`
			Options []struct {
				ID int64 `json:"id"`
			} `json:"options"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &saved); w.Code != 200 || err != nil || saved.Data.Version != "1" || saved.Data.Pending || len(saved.Data.Options) != 1 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	for _, want := range []string{`"market_id":"us"`, `"enabled":true`, `"title":"Standard"`, `"free_over":""`, `"bands":[]`, `"transit_time":{"minimum":3,"maximum":5}`, `"collections":[]`, `"locations":[]`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("saved option lacks %s: %s", want, w.Body)
		}
	}
	id := saved.Data.Options[0].ID
	with := func(old, replacement string) string { return strings.Replace(option, old, replacement, 1) }
	next := with(`"expected_version":"0","idempotency_key":"shipping-intent-0001"`, `"expected_version":"1","idempotency_key":"shipping-intent-0002"`)
	withCarrier := strings.Replace(next, `"title":"Standard"`, `"title":"Standard","delivery":"address","carriers":["dhl"]`, 1)
	if w := request(r, store, "POST", "/api/v1/shipping/save-option", withCarrier); w.Code != 422 || !strings.Contains(w.Body.String(), `"location":"body.carriers"`) {
		t.Fatalf("carrier list must be empty: %d %s", w.Code, w.Body)
	}
	pickup := strings.Replace(next, `"title":"Standard"`, `"title":"Standard","delivery":"pickup_point"`, 1)
	if w := request(r, store, "POST", "/api/v1/shipping/save-option", pickup); w.Code != 422 || !strings.Contains(w.Body.String(), `"location":"body.delivery"`) {
		t.Fatalf("pickup option: %d %s", w.Code, w.Body)
	}
	intent := func(n int, rest string) string {
		return fmt.Sprintf(`{"expected_version":"1","idempotency_key":"shipping-intent-%04d",%s}`, n, rest)
	}
	for _, tc := range []struct {
		name, action, body string
		status             int
		code               string
	}{
		{"the same request again", "save-option", option, 200, ""},
		{"the key with another body", "save-option", with(`"title":"Standard"`, `"title":"Other"`), 409, "idempotency_conflict"},
		{"a stale version", "save-option", with("shipping-intent-0001", "shipping-intent-0003"), 409, "shipping_conflict"},
		{"a broken rule", "save-option", strings.Replace(next, `"title":"Standard"`, `"title":"  "`, 1), 422, "invalid_shipping"},
		{"an amount beyond the store's decimals", "save-option", strings.Replace(next, `"cost":"5"`, `"cost":"5.001"`, 1), 422, "invalid_shipping"},
		{"an unknown location", "save-option", strings.Replace(next, `"locations":[]`, `"locations":[9]`, 1), 422, "invalid_shipping"},
		{"prices of two kinds", "save-option", strings.Replace(next, `"locations":[]}]`, `"locations":[]},{"id":"by-amount","type":"amount","cost":"","bands":[{"minimum":"0","maximum":"","cost":"4"}],"delivery_details":"","collections":[7],"locations":[]}]`, 1), 422, `invalid_shipping","message":"Every price in a shipping option uses the same pricing.","details":[{"field":"body.rates[1].type`},
		{"a further price for everything", "save-option", strings.Replace(next, `"locations":[]}]`, `"locations":[]},{"id":"again","type":"flat","cost":"7","bands":[],"delivery_details":"","collections":[],"locations":[]}]`, 1), 422, `invalid_shipping","message":"Choose the products or locations this price is for.","details":[{"field":"body.rates[1].collections`},
		{"an incomplete order", "reorder-options", intent(4, fmt.Sprintf(`"market_id":"us","ids":[%d,%d]`, id, id+1)), 422, "invalid_shipping"},
		{"an unknown market", "save-option", strings.Replace(next, `"market_id":"us"`, `"market_id":"mars"`, 1), 404, "not_found"},
		{"an unknown option", "delete-option", intent(5, `"market_id":"us","id":999999999`), 404, "not_found"},
		{"a market that follows another", "save-option", strings.Replace(next, `"market_id":"us"`, `"market_id":"ca"`, 1), 409, "shipping_conflict"},
		{"a policy for Store default", "set-policy", intent(6, `"market_id":"us","mode":"inherit"`), 409, "shipping_conflict"},
		{"a policy for a market that is gone", "set-policy", intent(7, `"market_id":"mars","mode":"custom"`), 404, "not_found"},
		{"a policy", "set-policy", intent(9, `"market_id":"ca","mode":"custom"`), 200, ""},
		{"a body without its fields", "save-option", `{"expected_version":"1","idempotency_key":"x"}`, 422, ""},
		{"a negative price", "save-option", strings.Replace(next, `"cost":"5"`, `"cost":"-5"`, 1), 422, ""},
		{"a removed action", "save-pickup", next, 422, ""},
		{"an unknown action", "unknown", `{}`, 422, ""},
	} {
		w := request(r, store, "POST", "/api/v1/shipping/"+tc.action, tc.body)
		if w.Code != tc.status || (tc.code != "" && !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`)) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	// "a policy" moved the revision: it is written with the runtime, in the store's markets document.
	w = request(r, store, "POST", "/api/v1/shipping/delete-option", fmt.Sprintf(`{"expected_version":"2","idempotency_key":"shipping-intent-0008","market_id":"us","id":%d}`, id))
	// Canada kept the copy it got when it started to customize.
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"3"`) || !strings.Contains(w.Body.String(), `"pending":false`) || strings.Contains(w.Body.String(), `"market_id":"us"`) || strings.Count(w.Body.String(), `"market_id":"ca"`) != 1 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	// Another store does not see these options.
	elsewhere, other, _ := router(t)
	if w := request(elsewhere, other, "GET", "/api/v1/shipping", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"version":"0"`) || !strings.Contains(w.Body.String(), `"options":[]`) {
		t.Errorf("another store's shipping: %d %s", w.Code, w.Body)
	}
}

func TestSaveAddressWithEmptyCarriers(t *testing.T) {
	r, store, _ := router(t)
	body := strings.Replace(option, `"title":"Standard"`, `"title":"Standard","delivery":"address","carriers":[]`, 1)
	if w := request(r, store, "POST", "/api/v1/shipping/save-option", body); w.Code != 200 || !strings.Contains(w.Body.String(), `"delivery":"address"`) {
		t.Fatalf("address delivery: %d %s", w.Code, w.Body)
	}
}

// refusedByRoute posts save-option bodies and expects each to be refused with
// 422 by the transport, before the module changes anything of the store.
func refusedByRoute(t *testing.T, bodies map[string]string) {
	t.Helper()
	r, store, db := router(t)
	for name, body := range bodies {
		if w := request(r, store, "POST", "/api/v1/shipping/save-option", body); w.Code != 422 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	var changed int
	if err := db.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM store_runtime WHERE true) + (SELECT count(*) FROM shipping_options WHERE true) + (SELECT count(*) FROM audit_events WHERE true)`).Scan(&changed); err != nil || changed != 0 {
		t.Fatalf("refused bodies reached the module: %d rows (%v)", changed, err)
	}
}

// Rates have no state or postcode conditions (shipping.md "Option"): a body
// naming them is refused by the route.
func TestShippingRefusesRegionConditions(t *testing.T) {
	refusedByRoute(t, map[string]string{
		"states":    strings.Replace(option, `"collections":[]`, `"collections":[],"states":["US:CA"]`, 1),
		"postcodes": strings.Replace(option, `"collections":[]`, `"collections":[],"postcodes":["902*"]`, 1),
	})
}

// Retired fields are refused, not ignored (shipping.md "Option": any other
// key is refused): the option-level delivery time, the rate conditions
// wrapper, and what belonged to zone methods and pickup options.
func TestShippingRefusesRetiredFields(t *testing.T) {
	refusedByRoute(t, map[string]string{
		"delivery_time": strings.Replace(option, `"title":"Standard"`, `"title":"Standard","delivery_time":"3-5 days"`, 1),
		"conditions":    strings.Replace(option, `"collections":[],"locations":[]`, `"conditions":{"collections":[],"locations":[]}`, 1),
		"transit text":  strings.Replace(option, `{"minimum":3,"maximum":5}`, `"3-5 days"`, 1),
		"method":        strings.Replace(option, `"title":"Standard"`, `"title":"Standard","method":"merqa_shipping"`, 1),
		"location_id":   strings.Replace(option, `"title":"Standard"`, `"title":"Standard","location_id":3`, 1),
		"zone_id":       strings.Replace(option, `"title":"Standard"`, `"title":"Standard","zone_id":40`, 1),
	})
}
