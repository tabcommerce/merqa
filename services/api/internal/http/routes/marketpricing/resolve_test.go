package marketpricing

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	markets "tabcommerce.io/api/internal/modules/marketpricing"
	"tabcommerce.io/platform/pgtest"
)

func TestResolveCatalogFile(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	r := nativeDBRouter(db)
	store := pgtest.Store(t, db)
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind,sku) VALUES(1,'Tea','tea','active','simple','TEA'),(2,'Cup','cup','active','simple','cup')`); err != nil {
		t.Fatal(err)
	}
	var version, item string
	if err := db.QueryRow(ctx, `WITH seed AS (INSERT INTO commerce.catalog_settings DEFAULT VALUES RETURNING version,commerce.replace_catalogs('[{"id":"eu","name":"Europe","currency":"EUR","currency_decimals":2}]')) SELECT version::text,(SELECT id::text FROM commerce.sale_items WHERE product_id=1) FROM seed`).Scan(&version, &item); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/catalogs/eu/prices/"
	send := func(action string, body any, want int) string {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res := do(r, store, "POST", path+action, string(raw))
		if res.Code != want {
			t.Fatalf("%s: %d %s", action, res.Code, res.Body)
		}
		return res.Body.String()
	}
	resolve := func(body map[string]any, valid bool) (*CatalogPriceListSource, CatalogPriceListResult) {
		t.Helper()
		body["expected_version"] = version
		res := send("resolve", body, 200)
		var data struct {
			Data struct {
				Source  *CatalogPriceListSource
				Preview CatalogPriceListResult
			}
		}
		if err := json.Unmarshal([]byte(res), &data); err != nil || data.Data.Preview.Valid != valid || (data.Data.Source != nil) != valid {
			t.Fatalf("unexpected resolve: %s", res)
		}
		return data.Data.Source, data.Data.Preview
	}
	source, preview := resolve(map[string]any{"csv": "SKU,Fixed Price,Published\ntea,2.35,TRUE\ncup,5,TRUE"}, true)
	if source.ExpectedVersion != version || len(source.List.Rows) != 2 || source.List.Rows[0].SaleItemID.String() != item || source.List.Rows[0].ExpectedPriceVersion != "absent" || preview.Rows[0].Line != 2 || preview.Summary.Ready != 2 {
		t.Fatalf("%+v %+v", source, preview)
	}
	send("resolve", map[string]any{"expected_version": uuid.NewString(), "csv": "SKU,Price\ntea,1"}, 409)
	send("resolve", map[string]any{"expected_version": version, "csv": "SKU,Price\ntea,1", "xlsx": "YmFk"}, 422)
	resolve(map[string]any{"csv": "SKU,Fixed Price,Published\ntea,2.35,FALSE"}, false)
	resolve(map[string]any{"csv": "SKU,Fixed Price\nmissing,1"}, false)
	send("preview", map[string]any{"expected_version": version, "csv": "SKU,Price\ntea,1"}, 422)
	var count int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM commerce.catalog_prices)+(SELECT count(*) FROM commerce.catalog_price_receipts)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("resolve mutated catalog", count, err)
	}
	cmd := CatalogPriceListApply{CatalogPriceListSource: *source, PreviewToken: preview.Token, RequestKey: uuid.New()}
	result := send("apply", cmd, 200)
	var out priceListOutput
	if err := json.Unmarshal([]byte(result), &out.Body); err != nil || out.Body.Data.Summary.Saved != 2 {
		t.Fatalf("apply: %s", result)
	}
	var current string
	if err := db.QueryRow(ctx, `SELECT price_version::text FROM commerce.catalog_prices WHERE sale_item_id=$1`, item).Scan(&current); err != nil || out.Body.Data.Rows[0].After.PriceVersion != current {
		t.Fatalf("stale apply result: %v %s %s", err, current, result)
	}
	if again := send("apply", cmd, 200); again != result {
		t.Fatalf("changed on replay: %s", again)
	}
	stale := cmd
	stale.RequestKey = uuid.New()
	send("apply", stale, 409)
	export := do(r, store, "GET", path+"export?scope=all&format=xlsx", "")
	var book priceListExportOutput
	if err := json.Unmarshal(export.Body.Bytes(), &book.Body); err != nil || book.Body.Data.Rows != 2 {
		t.Fatalf("export: %s", export.Body)
	}
	_, unchanged := resolve(map[string]any{"xlsx": book.Body.Data.XLSX}, true)
	if unchanged.Summary.Unchanged != 2 {
		t.Fatalf("workbook changed prices: %+v", unchanged)
	}

	second, check := resolve(map[string]any{"csv": "ID,Price\n1,7"}, true)
	send("apply", CatalogPriceListApply{CatalogPriceListSource: *second, PreviewToken: check.Token, RequestKey: uuid.New()}, 200)
	if again := send("apply", cmd, 200); again != result {
		t.Fatal("replay followed a later edit")
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind,sku) VALUES(3,'Bowl','bowl','active','simple','tea')`); err != nil {
		t.Fatal(err)
	}
	resolve(map[string]any{"csv": "SKU,Price\ntea,3"}, false)
	resolve(map[string]any{"csv": "SKU,ID,Price\ntea,3,3"}, true)
	send("resolve", map[string]any{"expected_version": version, "csv": "ID,Published\n1,FALSE"}, 422)
	if res := do(r, uuid.Nil, "POST", path+"resolve", `{"expected_version":"v","csv":"ID,Price\n1,3"}`); res.Code != 401 {
		t.Fatal(res.Code)
	}
}

// A compressed workbook can resolve to a much larger command than the uploaded file.
// Exercise Huma's actual request limits. Missing identity stops both handlers after
// decoding and validation, before a service or database is needed.
func TestFullCatalogPriceListFitsPreviewAndApply(t *testing.T) {
	router := chi.NewRouter()
	NewHandler(nil).registerPriceLists(humachi.New(router, huma.DefaultConfig("test", "1")))
	price, compare := "999999999999.9998", "999999999999.9999"
	tiers := make([]CatalogPriceBreak, 20)
	for i := range tiers {
		tiers[i] = CatalogPriceBreak{MinimumQuantity: 980 + i, Price: price}
	}
	rows := make([]CatalogPriceListRow, markets.MaxPriceListRows)
	for i := range rows {
		rows[i] = CatalogPriceListRow{SaleItemID: uuid.New(), ExpectedPriceVersion: uuid.NewString(), Price: &price, CompareAtPrice: &compare, QuantityPrices: tiers}
	}
	source := CatalogPriceListSource{ExpectedVersion: uuid.NewString(), List: CatalogPriceList{Fields: []string{"price", "compare_at_price", "quantity_prices"}, Rows: rows}}
	command := CatalogPriceListApply{CatalogPriceListSource: source, RequestKey: uuid.New(), PreviewToken: strings.Repeat("a", 64)}
	for action, body := range map[string]any{"preview": source, "apply": command} {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		path := "/api/v1/catalogs/eu/prices/" + action
		if res := do(router, uuid.Nil, "POST", path, string(raw)); res.Code != http.StatusUnauthorized {
			t.Errorf("%s rejected %d bytes before authentication: HTTP %d", action, len(raw), res.Code)
		}
		if res := do(router, uuid.Nil, "POST", path, strings.Repeat(" ", 9<<20)); res.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s should reject oversized requests, got HTTP %d", action, res.Code)
		}
	}
}
