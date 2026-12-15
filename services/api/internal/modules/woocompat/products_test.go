package woocompat_test

import (
	"encoding/json"
	"testing"
)

func TestCategoriesFieldProjectsCollections(t *testing.T) {
	f := setup(t)
	for _, sql := range []string{`INSERT INTO commerce.collections(id,title,slug,mode,storefront_visible,sort_order) VALUES(77,'Winter','winter','manual',true,'title_asc')`, `INSERT INTO commerce.collection_products(collection_id,product_id,position,manual) VALUES(77,810,1,true)`} {
		if _, err := f.db.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	w := f.call("GET", "products/810", "")
	var p struct {
		Categories []struct {
			ID         int64
			Name, Slug string
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 200 || len(p.Categories) != 1 || p.Categories[0].ID != 77 || p.Categories[0].Name != "Winter" || p.Categories[0].Slug != "winter" {
		t.Fatal(w.Code, w.Body.String(), err)
	}
}

func TestWooAttributes(t *testing.T) {
	f := setup(t)
	_, err := f.db.Exec(t.Context(), `WITH o AS (INSERT INTO commerce.product_options(product_id,name,position) VALUES(811,'Colour',1) RETURNING id),
 x AS (INSERT INTO commerce.product_option_values(option_id,name,position) SELECT id,'Green',1 FROM o RETURNING id,option_id)
 INSERT INTO commerce.variant_option_values SELECT 812,option_id,id FROM x`)
	if err != nil {
		t.Fatal(err)
	}
	if w := f.call("PUT", "products/810", `{"stock_quantity":12,"attributes":[{"name":"Injected","options":["X"]}]}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	product := `[{"id":0,"name":"Colour","options":["Green"],"position":0,"variation":true,"visible":true}]`
	for _, tc := range []struct{ path, want string }{
		{"products/811", product}, {"products", product}, {"products/811/variations", `[{"id":0,"name":"Colour","option":"Green"}]`}, {"products/810", "[]"},
	} {
		w := f.call("GET", tc.path, "")
		var rows []struct {
			ID         int64
			Attributes json.RawMessage
		}
		body := w.Body.Bytes()
		if len(body) > 0 && body[0] == '{' {
			body = []byte("[" + string(body) + "]")
		}
		if err := json.Unmarshal(body, &rows); err != nil || w.Code != 200 {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
		found := false
		for _, row := range rows {
			if tc.path == "products" && row.ID != 811 {
				continue
			}
			found = true
			if string(row.Attributes) != tc.want {
				t.Errorf("%s: %s", tc.path, row.Attributes)
			}
		}
		if !found {
			t.Fatal(tc.path)
		}
	}
}
