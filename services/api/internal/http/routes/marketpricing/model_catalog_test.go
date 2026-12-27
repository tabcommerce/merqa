package marketpricing

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

func TestCatalogRejectsUnknownTargetAtomically(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	router := nativeRouter(t)
	version := uuid.New()
	if _, err := db.Exec(ctx, `WITH seed AS (INSERT INTO commerce.catalog_settings(version) VALUES($1) RETURNING version) SELECT commerce.replace_catalogs('[{"id":"retail","currency":"EUR","currency_decimals":2}]') FROM seed`, version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind)
		VALUES (10,'Tea','tea','active','simple')`); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/catalogs/retail/prices"
	resp := do(router, store, http.MethodPut, path, priceRequest(t, db, version.String(), `[{"product_id":10,"price":"1.25"},{"product_id":99,"price":"3.50"}]`))
	if resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("mixed catalog patch: %d %s", resp.Code, resp.Body)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM commerce.catalog_prices`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial write: %d, %v", count, err)
	}
}

func TestConcurrentPriceCommands(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	store := pgtest.Store(t, db)
	router := nativeRouter(t)
	var catalogVersion, item string
	if _, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(12,'Cup','cup','active','simple')`); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `WITH seed AS (INSERT INTO commerce.catalog_settings DEFAULT VALUES RETURNING version,commerce.replace_catalogs('[{"id":"retail","currency":"EUR","currency_decimals":2}]')) SELECT version::text,(SELECT id::text FROM commerce.sale_items WHERE product_id=12) FROM seed`).Scan(&catalogVersion, &item); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/catalogs/retail/prices"
	body := func(key, version, amount string) string {
		return `{"request_key":"` + key + `","expected_version":"` + catalogVersion + `","prices":[{"sale_item_id":"` + item + `","expected_price_version":"` + version + `","price":` + amount + `}]}`
	}
	type result struct {
		code       int
		data, body string
	}
	put := func(payload string) result {
		r := do(router, store, http.MethodPut, path, payload)
		return result{r.Code, r.Body.String(), payload}
	}
	race := func(expect string) string {
		t.Helper()
		results := make(chan result, 2)
		for _, price := range []string{`"2.00"`, `"3.00"`} {
			go func() { results <- put(body(uuid.NewString(), expect, price)) }()
		}
		win, lose := <-results, <-results
		if win.code != 200 {
			win, lose = lose, win
		}
		if win.code != 200 || lose.code != 409 {
			t.Fatalf("concurrent writes: %+v %+v", win, lose)
		}
		if replay := put(win.body); replay != win {
			t.Fatalf("replay: %+v", replay)
		}
		if changed := put(strings.Replace(win.body, `"price":"`, `"price":"1`, 1)); changed.code != 409 {
			t.Fatalf("changed intent: %+v", changed)
		}
		var out struct {
			Data struct {
				Prices []struct {
					Version string `json:"price_version"`
				}
			}
		}
		if err := json.Unmarshal([]byte(win.data), &out); err != nil || len(out.Data.Prices) != 1 || out.Data.Prices[0].Version == expect {
			t.Fatalf("price version: %s", win.data)
		}
		return out.Data.Prices[0].Version
	}
	v := race("absent")
	// Both competitors must change the row.
	next := put(body(uuid.NewString(), v, `"4.00"`))
	if next.code != 200 {
		t.Fatal(next)
	}
	if err := db.QueryRow(ctx, `SELECT price_version::text FROM commerce.catalog_prices WHERE sale_item_id=$1`, item).Scan(&v); err != nil {
		t.Fatal(err)
	}
	v = race(v)
	if res := put(body(uuid.NewString(), v, "null")); res.code != 200 {
		t.Fatal(res)
	}
	for _, stale := range []string{"absent", v} {
		if res := put(body(uuid.NewString(), stale, `"9.00"`)); res.code != 409 {
			t.Fatal(res)
		}
	}
}
