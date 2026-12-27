package woocompat_test

import (
	"encoding/json"
	"testing"
)

func TestERPBasePriceIsolation(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if _, err := f.db.Exec(ctx, `
		INSERT INTO commerce.catalog_settings DEFAULT VALUES; SELECT commerce.replace_catalogs('[{"id":"market","currency":"EUR","currency_decimals":2},{"id":"company","currency":"EUR","currency_decimals":2}]');
		INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor)
		SELECT c.id,i.id,c.amount FROM commerce.sale_items i
		CROSS JOIN (VALUES ('market',350),('company',275)) c(id,amount)
		WHERE i.product_id IN (810,811)`); err != nil {
		t.Fatal(err)
	}
	type price struct {
		ID      int64  `json:"id"`
		Regular string `json:"regular_price"`
		Sale    string `json:"sale_price"`
	}
	for _, tc := range []struct {
		path, read, body string
		want             price
	}{
		{"products/810", "products/810", `{"regular_price":"12","sale_price":"9"}`, price{810, "12", "9"}},
		{"products/811/variations/812", "products/811/variations", `{"regular_price":"14","sale_price":"11"}`, price{812, "14", "11"}},
	} {
		if w := f.call("PUT", tc.path, tc.body); w.Code != 200 {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
		w := f.call("GET", tc.read, "")
		var got []price
		if tc.path == tc.read {
			var product price
			if err := json.Unmarshal(w.Body.Bytes(), &product); err != nil {
				t.Fatal(err)
			}
			got = []price{product}
		} else if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || len(got) != 1 || got[0] != tc.want {
			t.Fatalf("ERP readback %s: %d %s", tc.read, w.Code, w.Body.String())
		}
	}
	if w := f.call("PUT", "products/810/variations/812", `{"regular_price":"1"}`); w.Code != 404 {
		t.Fatalf("wrong variation parent: %d %s", w.Code, w.Body.String())
	}
	var ok bool
	err := f.db.QueryRow(ctx, `SELECT
		(SELECT regular_price=12 AND sale_price=9 FROM commerce.products WHERE id=810) AND
		(SELECT regular_price=14 AND sale_price=11 FROM commerce.product_variants WHERE id=812 AND product_id=811) AND
		count(*)=4 AND bool_and((catalog_id='market' AND price='3.50') OR (catalog_id='company' AND price='2.75'))
		FROM commerce.catalog_price_values p JOIN commerce.sale_items i ON i.id=p.sale_item_id
		WHERE coalesce(i.variant_id,i.product_id) IN (810,812)`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("ERP base prices and independent catalog prices: ok=%v err=%v", ok, err)
	}
}
