package marketpricing

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"

	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/http/identity"
	coreroutes "tabcommerce.io/api/internal/http/routes/markets"
	"tabcommerce.io/api/internal/modules/audit"
	module "tabcommerce.io/api/internal/modules/marketpricing"
	coremarkets "tabcommerce.io/api/internal/modules/markets"
	"tabcommerce.io/api/internal/modules/runtime"
	catalogdb "tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func nativeRouter(t *testing.T) *chi.Mux { return nativeDBRouter(pgtest.Pool(t)) }
func nativeDBRouter(db *pgxpool.Pool) *chi.Mux {
	router := chi.NewRouter()
	api := humachi.New(router, huma.DefaultConfig("test", "1"))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	log := audit.New(audit.Deps{DB: db, Logger: logger})
	// As bootstrap markets_ee.go wires it: core market routes under the EE policy, plus the EE routes.
	coreroutes.NewHandler(coremarkets.New(coremarkets.Deps{DB: db, Audit: log, Logger: logger, Runtime: runtime.New(runtime.Deps{DB: db, Logger: logger}),
		Policy: module.NewPolicy(coremarkets.PolicyDeps{})})).Register(api)
	NewHandler(module.New(module.Deps{Audit: log, DB: db})).Register(api)
	return router
}

// withMarkets is a store whose markets document holds rows and fx.
func withMarkets(t *testing.T, rows, fx string) uuid.UUID {
	t.Helper()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(context.Background(), `INSERT INTO store_markets ( markets, fx) VALUES ( $1, $2)`, rows, fx); err != nil {
		t.Fatal(err)
	}
	return store
}

func do(router http.Handler, store uuid.UUID, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if store != uuid.Nil {
		req = req.WithContext(identity.WithStore(req.Context(), uuid.NewSHA1(store, []byte("owner")), store))
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

const settings = `{"shop_currency":"USD","markets":[],"conflicts":[]}`

const usStored = `{"id":"us","name":"US","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US"]}`

var eu = `{"id":"eu","name":"Europe","primary":false,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.92","price_adjustment_percent":0,"rounding":"none","languages":["fr_FR"]}`

func TestMarketsUseNativeStore(t *testing.T) {
	store := withMarkets(t, `[`+usStored+`]`, `{}`)
	router := nativeRouter(t)
	if rec := do(router, uuid.Nil, "GET", "/api/v1/markets", ""); rec.Code != 401 {
		t.Fatalf("unauthenticated: %d", rec.Code)
	}
	// The platform's document, described by the store's Bridge.
	if rec := do(router, store, "GET", "/api/v1/markets", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"1"`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	// A save is checked by Bridge against the stored rows, stored on the platform and delivered.
	rec := do(router, store, "PUT", "/api/v1/markets", `{"expected_version":"1","markets":[`+usStored+`,`+eu+`]}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"version":"2"`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	for _, tc := range []struct{ method, path, body string }{{"GET", "/api/v1/markets/eu/prices?product_ids=7,8", ""}, {"PUT", "/api/v1/markets/eu/prices", `{"prices":[{"product_id":7,"price":"25.00"}]}`}} {
		rec := do(router, store, tc.method, tc.path, tc.body)
		if rec.Code != 404 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
}
func TestMarketWritesValidateInput(t *testing.T) {
	store := uuid.New()
	router := nativeRouter(t)
	for _, body := range []string{
		`{"markets":[` + eu + `]}`,
		`{"expected_version":"v1","markets":[` + strings.Replace(eu, `"none"`, `"ceil"`, 1) + `]}`,
		`{"expected_version":"v1","markets":[` + strings.Replace(eu, `"0.92"`, `"-1"`, 1) + `]}`,
		`{"expected_version":"v1","markets":[]}`,
	} {
		if rec := do(router, store, "PUT", "/api/v1/markets", body); rec.Code != 422 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if rec := do(router, store, "PUT", "/api/v1/markets/eu/prices", `{"prices":[{"product_id":7,"price":"1.234567"}]}`); rec.Code != 404 {
		t.Errorf("price decimals: %d", rec.Code)
	}
}

func TestStaleMarketsAreAConflict(t *testing.T) {
	store := withMarkets(t, `[`+usStored+`]`, `{}`)
	router := nativeRouter(t)
	if rec := do(router, store, "PUT", "/api/v1/markets", `{"expected_version":"old","markets":[`+usStored+`,`+eu+`]}`); rec.Code != 409 || !strings.Contains(rec.Body.String(), "edit_conflict") {
		t.Fatalf("stale save: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCatalogRoutesValidateAndUseVerifiedStore(t *testing.T) {
	store := withMarkets(t, `[`+usStored+`]`, `{}`)
	router := nativeRouter(t)
	if rec := do(router, uuid.Nil, "GET", "/api/v1/catalogs", ""); rec.Code != 401 {
		t.Fatalf("unauthenticated %d", rec.Code)
	}
	if rec := do(router, store, "GET", "/api/v1/catalogs", ""); rec.Code != 200 {
		t.Fatalf("get %d", rec.Code)
	}
	var initial struct{ Data CatalogSettings }
	if err := json.Unmarshal(do(router, store, "GET", "/api/v1/catalogs", "").Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"expected_version":"v2","catalogs":[{"id":"eu","selection":"bad"}]}`, `{"catalogs":[]}`} {
		if rec := do(router, store, "PUT", "/api/v1/catalogs", body); rec.Code != 422 {
			t.Errorf("validation %d", rec.Code)
		}
	}
	if _, err := pgtest.Pool(t).Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES (7,'Coat','coat','active','variable'); INSERT INTO commerce.product_variants(id,product_id) VALUES(8,7),(9,7)`); err != nil {
		t.Fatal(err)
	}
	catalog := `{"id":"eu","name":"EU","currency":"EUR","currency_decimals":2,"price_adjustment_percent":0,"include_compare_at_price":true,"selection":"all","product_ids":[],"market_ids":[],"excluded_variants":`
	for _, bad := range []string{`[{"product_id":7,"variant_ids":[]}]`, `[{"product_id":7,"variant_ids":[8,8]}]`, `[{"product_id":0,"variant_ids":[8]}]`} {
		if rec := do(router, store, "PUT", "/api/v1/catalogs", `{"expected_version":"v2","catalogs":[`+catalog+bad+`}]}`); rec.Code != 422 {
			t.Errorf("variant exclusions %s: %d", bad, rec.Code)
		}
	}
	rec := do(router, store, "PUT", "/api/v1/catalogs", `{"expected_version":"`+initial.Data.Version+`","catalogs":[`+catalog+`[{"product_id":7,"variant_ids":[8,9]}]}]}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"variant_ids":[8,9]`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, amount := range []string{`"-1"`, `"1.12345"`, `12`} {
		rec := do(router, store, "PUT", "/api/v1/catalogs/shared-eu/prices", `{"expected_version":"v2","prices":[{"product_id":7,"price":null,"compare_at_price":`+amount+`}]}`)
		if rec.Code != 422 {
			t.Errorf("invalid compare-at reached handler: %d", rec.Code)
		}
	}
	if rec := do(router, store, "GET", "/api/v1/catalogs/eu/prices?product_ids=7,8", ""); rec.Code != 200 {
		t.Fatalf("read prices %d", rec.Code)
	}
}

func TestCatalogPricesIncludeAutomaticPricesInRequestOrder(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	router := nativeRouter(t)

	version := uuid.New()
	if _, err := db.Exec(ctx, `WITH seed AS (INSERT INTO commerce.catalog_settings(version) VALUES($1) RETURNING version) SELECT commerce.replace_catalogs('[{"id":"retail","currency":"EUR","currency_decimals":2}]') FROM seed`, version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind)
	SELECT n,'Item',n::text,'active','simple' FROM generate_series(7,9) n`); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/catalogs/retail/prices"
	put := func(prices string) *httptest.ResponseRecorder {
		return do(router, store, "PUT", path, priceRequest(t, db, version.String(), prices))
	}
	const fixed7 = `{"product_id":7,"price":"7.50","compare_at_price":"9.00","quantity_prices":[{"minimum_quantity":3,"price":"5.25"}]}`
	const fixed9 = `{"product_id":9,"price":"2.00","compare_at_price":null}`
	const auto7 = `{"product_id":7,"price":null,"compare_at_price":null}`
	const auto8 = `{"product_id":8,"price":null,"compare_at_price":null}`
	const auto9 = `{"product_id":9,"price":null,"compare_at_price":null}`
	assertPrices := func(t *testing.T, rec *httptest.ResponseRecorder, want string) {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("prices: %d %s", rec.Code, rec.Body)
		}
		var got struct {
			Data struct {
				Catalog string
				Prices  []map[string]any
			}
		}
		var expected []map[string]any
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
		err := json.Unmarshal(rec.Body.Bytes(), &got)
		for _, p := range got.Data.Prices {
			if p["sale_item_id"] == nil || p["price_version"] == "" {
				t.Fatalf("missing identity or version: %v", p)
			}
			delete(p, "sale_item_id")
			delete(p, "price_version")
		}
		if err != nil || got.Data.Catalog != "retail" || !reflect.DeepEqual(got.Data.Prices, expected) {
			t.Fatalf("prices: got %s, want %s (decode error: %v)", rec.Body, want, err)
		}
	}
	assertPrices(t, put("["+fixed7+"]"), "["+fixed7+"]")
	for _, tc := range []struct{ ids, want string }{
		{"7,8,9", "[" + fixed7 + "," + auto8 + "," + auto9 + "]"},
		{"8,9", "[" + auto8 + "," + auto9 + "]"},
		{"7,8,7", "[" + fixed7 + "," + auto8 + "]"},
		{"9,7,8,7", "[" + auto9 + "," + fixed7 + "," + auto8 + "]"},
	} {
		t.Run(tc.ids, func(t *testing.T) {
			assertPrices(t, do(router, store, "GET", path+"?product_ids="+tc.ids, ""), tc.want)
		})
	}
	for _, ids := range []string{"", "7,0", "-1"} {
		if rec := do(router, store, "GET", path+"?product_ids="+ids, ""); rec.Code != 422 {
			t.Errorf("product_ids=%q: got %d, want 422: %s", ids, rec.Code, rec.Body)
		}
	}
	t.Run("set and clear", func(t *testing.T) {
		if rec := put("[" + fixed7 + "," + auto7 + "]"); rec.Code != 422 {
			t.Fatalf("duplicate price patch: got %d, want 422: %s", rec.Code, rec.Body)
		}
		const clearBase7 = `{"product_id":7,"price":null,"compare_at_price":null}`
		const tiersOnly7 = `{"product_id":7,"price":null,"compare_at_price":null,"quantity_prices":[{"minimum_quantity":3,"price":"5.25"}]}`
		assertPrices(t, put("["+clearBase7+"]"), "["+tiersOnly7+"]")
		const clear7 = `{"product_id":7,"price":null,"compare_at_price":null,"quantity_prices":[]}`
		assertPrices(t, put("["+fixed9+","+clear7+"]"), "["+fixed9+","+auto7+"]")
		assertPrices(t, do(router, store, "GET", path+"?product_ids=7,9", ""), "["+auto7+","+fixed9+"]")
		var stored []int64
		if err := db.QueryRow(ctx, `SELECT array_agg(s.product_id ORDER BY s.product_id) FROM commerce.catalog_price_values p JOIN commerce.sale_items s ON s.id=p.sale_item_id
			WHERE catalog_id='retail' AND (price IS NOT NULL OR compare_at_price IS NOT NULL OR quantity_prices<>'[]')`).Scan(&stored); err != nil || !reflect.DeepEqual(stored, []int64{9}) {
			t.Fatalf("stored IDs after clearing 7: %v (%v)", stored, err)
		}
	})
}

func TestCatalogAdminWritesCurrentOriginPolicy(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := withMarkets(t, `[`+usStored+`,`+eu+`]`, `{}`)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	peer := nativeDBRouter(peerDB)
	router := nativeRouter(t)
	request := func(id uuid.UUID, code int, method, path, body string) string {
		t.Helper()
		target := router
		if id == other {
			target = peer
		}
		r := do(target, id, method, path, body)
		if r.Code != code {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, r.Code, code, r.Body)
		}
		return r.Body.String()
	}
	version := func(body string) string {
		t.Helper()
		var res struct{ Data CatalogSettings }
		if err := json.Unmarshal([]byte(body), &res); err != nil || res.Data.Version == "" {
			t.Fatalf("invalid catalog response: %s (%v)", body, err)
		}
		return res.Data.Version
	}
	const catalogs = "/api/v1/catalogs"
	const prices = catalogs + "/retail/prices"
	v0 := version(request(store, 200, "GET", catalogs, ""))
	const definition = `,"catalogs":[{"id":"retail","name":"Retail","currency":"EUR","currency_decimals":2,"price_adjustment_percent":5,"include_compare_at_price":true,"selection":"all","product_ids":[],"market_ids":["eu"]}]}`
	v := version(request(store, 200, "PUT", catalogs, `{"expected_version":"`+v0+`"`+definition))
	request(store, 409, "PUT", catalogs, `{"expected_version":"`+v0+`"`+definition)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind,sku) VALUES(97,'Coat','coat','active','simple','C-97')`); err != nil {
		t.Fatal(err)
	}
	patch := func(code int, entries string) string {
		return request(store, code, "PUT", prices, priceRequest(t, db, v, "["+entries+"]"))
	}
	pair := `"expected_version":"` + v + `","list":{"fields":["price"],"rows":` + priceRows(t, db, `[{"product_id":97,"price":"1.00"},{"product_id":98,"price":"2.00"}]`) + `}`
	var invalid struct{ Data CatalogPriceListResult }
	rawMixed := request(store, 200, "POST", prices+"/preview", "{"+pair+"}")
	if err := json.Unmarshal([]byte(rawMixed), &invalid); err != nil || invalid.Data.Valid || len(invalid.Data.Rows) != 2 || invalid.Data.Rows[0].Status != "ready" || invalid.Data.Rows[1].Status != "invalid" {
		t.Fatalf("mixed preview: %s (%v)", rawMixed, err)
	}
	request(store, 422, "POST", prices+"/apply", `{`+pair+`,"request_key":"`+uuid.NewString()+`","preview_token":"`+invalid.Data.Token+`"}`)
	if got := request(store, 200, "GET", prices+"?product_ids=97,98", ""); !strings.Contains(got, `"product_id":97,"price":null,"compare_at_price":null`) {
		t.Fatalf("partial price write: %s", got)
	}
	const tier = `"quantity_prices":[{"minimum_quantity":3,"price":"5.25"}]`
	patch(200, `{"product_id":97,"price":"7.50","compare_at_price":"9.00",`+tier+`}`)
	patch(422, `{"product_id":97,"price":"8.125"},{"product_id":98,"price":"2.00"}`)
	patch(200, `{"product_id":97,"price":"6.75"}`)
	got := request(store, 200, "GET", prices+"?product_ids=97,98", "")
	if !strings.Contains(got, `"price":"6.75"`) || !strings.Contains(got, `"compare_at_price":"9.00"`) || !strings.Contains(got, tier) || !strings.Contains(got, `"product_id":98,"price":null,"compare_at_price":null`) {
		t.Fatalf("wrong price patch: %s", got)
	}

	preview := func() string {
		list := `"expected_version":"` + v + `","list":{"fields":["compare_at_price"],"rows":` + priceRows(t, db, `[{"product_id":97,"compare_at_price":"11.00"}]`) + `}`
		result := request(store, 200, "POST", prices+"/preview", `{`+list+`}`)
		var p struct{ Data CatalogPriceListResult }
		if err := json.Unmarshal([]byte(result), &p); err != nil || !p.Data.Valid || p.Data.Token == "" {
			t.Fatalf("editor preview: %s (%v)", result, err)
		}
		return `{` + list + `,"request_key":"` + uuid.NewString() + `","preview_token":"` + p.Data.Token + `"}`
	}
	old := preview()
	patch(200, `{"product_id":97,"price":"6.80"}`)
	request(store, 409, "POST", prices+"/apply", old)
	if applied := request(store, 200, "POST", prices+"/apply", preview()); !strings.Contains(applied, `"saved":1`) {
		t.Fatalf("editor did not save: %s", applied)
	}
	got = request(store, 200, "GET", prices+"?product_ids=97,98", "")
	if !strings.Contains(got, `"price":"6.80"`) || !strings.Contains(got, `"compare_at_price":"11.00"`) || !strings.Contains(got, tier) {
		t.Fatalf("editor changed untouched values: %s", got)
	}
	for _, format := range []string{"csv", "xlsx"} {
		raw := request(store, 200, "GET", prices+"/export?scope=priced&format="+format, "")
		var export struct{ Data CatalogPriceListExport }
		if err := json.Unmarshal([]byte(raw), &export); err != nil || export.Data.Rows != 1 || export.Data.Format != format {
			t.Fatalf("export: %s %v", raw, err)
		}
		if format == "csv" && !strings.Contains(export.Data.CSV, "6.80,11.00,3,5.25") {
			t.Fatal(export.Data.CSV)
		}
	}
	request(other, 404, "GET", prices+"?product_ids=97", "")
	patch(200, `{"product_id":97,"price":null,"compare_at_price":null,"quantity_prices":[]}`)
	if got := request(store, 200, "GET", prices+"?product_ids=97", ""); !strings.Contains(got, `"product_id":97,"price":null,"compare_at_price":null`) {
		t.Fatalf("cleared price did not return to automatic pricing: %s", got)
	}
}

func TestMarketSaveDetachesDirectCatalogs(t *testing.T) {
	const inheritance = `,"inheritance":{"catalogs":"inherit","currency":"custom","domain_language":"custom","shipping":"inherit"}`
	inherited := strings.TrimSuffix(eu, `}`) + inheritance + `}`
	keep := strings.ReplaceAll(strings.ReplaceAll(eu, `"eu"`, `"keep"`), `"FR"`, `"DE"`)
	gone := strings.ReplaceAll(strings.ReplaceAll(eu, `"eu"`, `"gone"`), `"FR"`, `"ES"`)
	ctx, db := t.Context(), pgtest.Pool(t)
	store := withMarkets(t, `[`+usStored+`,`+keep+`,`+eu+`,`+gone+`]`, `{}`)
	router := nativeRouter(t)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const definitions = `[{"id":"shared","currency":"EUR","currency_decimals":2,"product_ids":[],"market_ids":["eu","keep"]},{"id":"solo","currency":"EUR","currency_decimals":2,"product_ids":[],"market_ids":["gone"],"name":"Retain me"}]`
	version := uuid.New()
	peerDB := pgtest.IsolatedPool(t)
	const insert = `WITH seed AS (INSERT INTO commerce.catalog_settings(version) VALUES($1) RETURNING version) SELECT commerce.replace_catalogs($2) FROM seed`
	exec(insert, version, definitions)
	if _, err := peerDB.Exec(ctx, insert, version, definitions); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(7,'Item','item','active','simple')`)
	exec(`INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor) SELECT 'solo',id,225 FROM commerce.sale_items WHERE product_id=7`)
	save := func(v, rows string) {
		t.Helper()
		res := do(router, store, "PUT", "/api/v1/markets", `{"expected_version":"`+v+`","markets":[`+rows+`]}`)
		if res.Code != 200 {
			t.Fatalf("market save: %d %s", res.Code, res.Body)
		}
	}
	save("1", usStored+`,`+inherited+`,`+keep)
	check := func(db *pgxpool.Pool, want string) uuid.UUID {
		t.Helper()
		var v uuid.UUID
		var same bool
		if err := db.QueryRow(ctx, `SELECT version,commerce.catalog_document()=$1::jsonb FROM commerce.catalog_settings WHERE true`, want).Scan(&v, &same); err != nil || !same {
			t.Fatalf("catalog assignments after market save: want %s (matched=%v, err=%v)", want, same, err)
		}
		return v
	}
	want := `[{"id":"shared","currency":"EUR","currency_decimals":2,"product_ids":[],"market_ids":["keep"]},{"id":"solo","currency":"EUR","currency_decimals":2,"product_ids":[],"market_ids":[],"name":"Retain me"}]`
	v := check(db, want)
	if v == version || check(peerDB, definitions) != version {
		t.Fatal("unexpected catalog version change")
	}
	save("2", usStored+`,`+strings.Replace(inherited, `"catalogs":"inherit"`, `"catalogs":"custom"`, 1)+`,`+keep+`,`+gone)
	if check(db, want) != v {
		t.Fatal("reintroducing a market rewrote the catalog")
	}
	var price string
	if err := db.QueryRow(ctx, `SELECT price FROM commerce.catalog_price_values p JOIN commerce.sale_items s ON s.id=p.sale_item_id WHERE catalog_id='solo' AND product_id=7`).Scan(&price); err != nil || price != "2.25" {
		t.Fatalf("detached catalog price: %q, %v", price, err)
	}
}

func TestMarketSaveWaitsForCatalogConfiguration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := pgtest.Pool(t)
	store := withMarkets(t, `[`+usStored+`,`+eu+`]`, `{}`)
	router := nativeRouter(t)

	// A catalog writer is initializing this origin. Its uncommitted row is invisible
	// to a market save that does not take the origin lock first.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	q := catalogdb.New(tx)

	if err := q.EnsureNativeCatalogSettings(ctx); err != nil {
		t.Fatal(err)
	}
	initial, err := q.GetNativeCatalogSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v, err := q.ReplaceNativeCatalogSettings(ctx, catalogdb.ReplaceNativeCatalogSettingsParams{ExpectedVersion: initial.Version, Catalogs: []byte(`[{"id":"retail","currency":"EUR","currency_decimals":2,"product_ids":[],"market_ids":["eu"]}]`)})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- do(router, store, "PUT", "/api/v1/markets", `{"expected_version":"1","markets":[`+usStored+`]}`)
	}()
	for {
		var blocked bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1::int=ANY(pg_blocking_pids(pid)))`, tx.Conn().PgConn().PID()).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("save returned before catalog writer released lock: %d", r.Code)
		default:
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.Code != 200 {
			t.Fatal(r.Code, r.Body)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	res := do(router, store, "PUT", "/api/v1/catalogs", `{"expected_version":"`+v.String()+`","catalogs":[]}`)
	if res.Code != 409 {
		t.Fatalf("stale catalog write: %d %s", res.Code, res.Body)
	}
	row, err := catalogdb.New(db).GetNativeCatalogSettings(ctx)
	var defs []module.Catalog
	if err != nil || row.Version == v || json.Unmarshal(row.Catalogs, &defs) != nil || len(defs) != 1 || defs[0].ID != "retail" || len(defs[0].MarketIDs) != 0 {
		t.Fatalf("concurrently committed assignment: %s %v", row.Catalogs, err)
	}
}

func TestMarketFXModeAndState(t *testing.T) {
	store := withMarkets(t, `[`+usStored+`,`+strings.Replace(eu, `"rate":"0.92"`, `"rate":"0.92","rate_mode":"automatic"`, 1)+`]`, `{"eu":{"status":"failed","error":"stale_quote","date":"2026-10-01"}}`)
	router := nativeRouter(t)
	// The provenance is the platform's; Bridge is given it to describe.
	rec := do(router, store, "GET", "/api/v1/markets", "")
	if !strings.Contains(rec.Body.String(), `"stale_quote"`) {
		t.Fatalf("FX state lost: %s", rec.Body.String())
	}
	market := strings.Replace(eu, `"rate":"0.92"`, `"rate":"0.92","rate_mode":"automatic"`, 1)
	rec = do(router, store, "PUT", "/api/v1/markets", `{"expected_version":"1","markets":[`+usStored+`,`+market+`]}`)
	if rec.Code != 200 {
		t.Fatalf("mode: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"rate_mode":"automatic"`) {
		t.Fatalf("lost FX mode: %s", rec.Body)
	}

}

func TestCatalogQuantityPriceDTO(t *testing.T) {
	var input CatalogPricePatch
	source := []byte(`{"sale_item_id":"34714389-0167-4458-8434-6e320bc1f37d","expected_price_version":"absent","price":null,"compare_at_price":null,"quantity_prices":[{"minimum_quantity":3,"price":"75.00"}]}`)
	json.Unmarshal(source, &input)
	raw, _ := json.Marshal(catalogPriceInput(input))
	var output module.CatalogPrices
	json.Unmarshal([]byte(`{"catalog":"test","prices":[`+string(raw)+`]}`), &output)
	got, _ := json.Marshal(catalogPricesDTO(output))
	if !strings.Contains(string(got), `"quantity_prices":[{"minimum_quantity":3,"price":"75.00"}]`) {
		t.Fatalf("quantity prices lost: %s", got)
	}
}

// The EE registration accepts the full payload: every paid group of a stored
// market can change, the read-only storefront fields a client sends back are
// ignored, and reads pass Bridge's storefront fields and inert scopes through.
// Market locations and shared shipping are gone (shipping.md 2026-11-24): a
// request naming them is refused and a stored legacy location_ids is dropped.
func TestFullMarketSaveStillAcceptsPaidGroups(t *testing.T) {
	store := withMarkets(t, `[`+usStored+`,{"id":"fr","name":"France","primary":false,"countries":["FR"],"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US"],"location_ids":[4],"inheritance":{"currency":"inherit","catalogs":"inherit","domain_language":"inherit","shipping":"inherit"}}]`, `{}`)
	router := nativeRouter(t)
	rec := do(router, store, "GET", "/api/v1/markets", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"storefront":false,"storefront_id":"us"`) ||
		strings.Contains(rec.Body.String(), "location_ids") {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	us := `{"id":"us","name":"US","primary":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","price_adjustment_percent":0,"rounding":"none","languages":["en_US"],"storefront":true,"storefront_id":"us"}`
	fr := `{"id":"fr","name":"France","primary":false,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.92","rate_mode":"automatic","price_adjustment_percent":5,"rounding":"x99","languages":["fr_FR","en_US"],"domain":"",` +
		`"commerce":{"checkout":{"source":"custom","values":{"guest":"no"}}},"inheritance":{"currency":"custom","catalogs":"custom","domain_language":"custom","shipping":"custom"},"storefront":false,"storefront_id":"us","parent_id":""}`
	for _, removed := range []string{
		strings.Replace(fr, `"domain":"",`, `"domain":"","location_ids":[4],`, 1),
		strings.Replace(fr, `"shipping":"custom"}`, `"shipping":"custom","locations":"custom"}`, 1),
		strings.Replace(fr, `"shipping":"custom"}`, `"shipping":"shared"}`, 1),
	} {
		if rec := do(router, store, "PUT", "/api/v1/markets", `{"expected_version":"1","markets":[`+us+`,`+removed+`]}`); rec.Code != 422 {
			t.Errorf("removed market field accepted: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec = do(router, store, "PUT", "/api/v1/markets", `{"expected_version":"1","markets":[`+us+`,`+fr+`]}`)
	if rec.Code != 200 {
		t.Fatalf("full save: %d %s", rec.Code, rec.Body.String())
	}
	var stored []map[string]any
	if err := pgtest.Pool(t).QueryRow(t.Context(), `SELECT markets FROM store_markets WHERE true`).Scan(&stored); err != nil || len(stored) != 2 {
		t.Fatalf("stored markets: %v %v", stored, err)
	}
	saved := stored[1]
	inheritance := saved["inheritance"].(map[string]any)
	if saved["currency"] != "EUR" || saved["rate"] != "0.92" || saved["rate_mode"] != "automatic" || saved["rounding"] != "x99" || saved["price_adjustment_percent"] != 5.0 ||
		len(saved["languages"].([]any)) != 2 || saved["location_ids"] != nil || inheritance["locations"] != nil || saved["commerce"].(map[string]any)["checkout"] == nil ||
		inheritance["currency"] != "custom" || inheritance["catalogs"] != "custom" || inheritance["domain_language"] != "custom" {
		t.Fatalf("paid groups lost: %v", saved)
	}
	if _, ok := saved["storefront"]; ok {
		t.Fatalf("read-only storefront sent to Bridge: %v", saved)
	}
}

func priceRequest(t *testing.T, db *pgxpool.Pool, version, rows string) string {
	t.Helper()
	return `{"expected_version":"` + version + `","request_key":"` + uuid.NewString() + `","prices":` + priceRows(t, db, rows) + `}`
}
func priceRows(t *testing.T, db *pgxpool.Pool, raw string) string {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		var id, v string
		err := db.QueryRow(t.Context(), `SELECT coalesce(i.id,gen_random_uuid())::text,coalesce(p.price_version::text,'absent')
 FROM (VALUES ($1::bigint)) x(n) LEFT JOIN commerce.sale_items i ON coalesce(i.variant_id,i.product_id)=x.n
 LEFT JOIN commerce.catalog_prices p ON p.sale_item_id=i.id AND p.catalog_id='retail'`, int64(row["product_id"].(float64))).Scan(&id, &v)
		if err != nil {
			t.Fatal(err)
		}
		delete(row, "product_id")
		row["sale_item_id"] = id
		row["expected_price_version"] = v
	}
	b, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
