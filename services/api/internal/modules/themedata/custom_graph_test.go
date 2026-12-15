package themedata

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/values"
)

// Developer page data carries the same Custom Data graph the Storefront builds: CLI preview receives
// it as JSON and projects it with storefront.ApplyCustomData, so a theme renders product and variant
// fields and declared dynamic sources as the live store does.
func TestDeveloperPageDataCarriesTheStorefrontCustomData(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	c := seed(t, db, store)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	ref := func(kind string, id int64) string { return fmt.Sprintf(`{"kind":%q,"id":"%d"}`, kind, id) }
	exec(`INSERT INTO commerce.native_field_definitions(owner_type, namespace, key, name, value_type, is_list, public_read) VALUES
	  ('product', 'custom', 'material', 'Material', 'single_line_text_field', false, true),
	  ('product', 'custom', 'weight_g', 'Weight', 'number_integer', false, true),
	  ('product', 'custom', 'pairs_with', 'Pairs with', 'product_reference', true, true),
	  ('product', 'custom', 'best_size', 'Best size', 'variant_reference', false, true),
	  ('product', 'custom', 'about', 'About', 'page_reference', false, true),
	  ('product', 'internal', 'cost', 'Cost', 'single_line_text_field', false, false),
	  ('variant', 'custom', 'fit', 'Fit', 'single_line_text_field', false, true)`)
	exec(`INSERT INTO commerce.native_metafield_documents(source_id, owner_type, owner_id, values_json) VALUES
	  ($1, 'product', $2, jsonb_build_object('custom', jsonb_build_object('material', 'stoneware', 'weight_g', '420',
	      'pairs_with', jsonb_build_array($4::jsonb, $5::jsonb), 'best_size', $6::jsonb, 'about', $7::jsonb), 'internal', jsonb_build_object('cost', '3.10'))),
	  ($1, 'variant', $3, '{"custom":{"fit":"slim"}}')`,
		store, c.mug, c.small, ref("product", c.shirt), ref("product", c.draft), ref("variant", c.large), ref("page", c.about))
	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})

	// What CLI preview receives: the page as JSON, projected on its side.
	remote := func(in data.PageDataRequest) *data.PageData {
		t.Helper()
		page, err := s.Page(ctx, store, data.Context{}, in)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		var out data.PageData
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if err := storefront.ApplyCustomData(&out, in.DataPlan); err != nil {
			t.Fatal(err)
		}
		return &out
	}
	asMap := func(v any) map[string]any {
		switch m := v.(type) {
		case map[string]any:
			return m
		case interface{ AsMap() map[string]any }:
			return m.AsMap()
		case values.Metafield:
			return m
		}
		return nil
	}

	field := func(m data.Metafields, ns, key string) map[string]any {
		group, _ := m[ns].(map[string]any)
		return asMap(group[key])
	}
	page := remote(data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}, PerPage: 24})
	fields := page.Product.Metafields
	if fields["internal"] != nil {
		t.Fatalf("an admin-only field reached developer page data: %+v", fields)
	}
	if f := field(fields, "custom", "material"); f["value"] != "stoneware" || f["type"] != "single_line_text_field" || f["is_list"] != false {
		t.Fatalf("material: %#v", f)
	}
	if f := field(fields, "custom", "weight_g"); f["value"] != int64(420) {
		t.Fatalf("an integer stays an integer through JSON: %#v", f)
	}
	pairs, _ := field(fields, "custom", "pairs_with")["value"].([]any)
	if len(pairs) != 1 || asMap(pairs[0])["title"] != "Shirt" || asMap(pairs[0])["url"] != "/products/shirt" {
		t.Fatalf("a product list keeps its visible targets and drops the draft: %#v", pairs)
	}
	best := asMap(field(fields, "custom", "best_size")["value"])
	if best["id"] != fmt.Sprint(c.large) || best["url"] != fmt.Sprintf("/products/shirt?variant=%d", c.large) || asMap(best["product"])["title"] != "Shirt" {
		t.Fatalf("variant reference: %#v", best)
	}
	if about := asMap(field(fields, "custom", "about")["value"]); about["title"] != "About" || about["url"] != "/pages/about" {
		t.Fatalf("page reference: %#v", about)
	}

	// Variant fields ride on the variants of a listed product.
	page = remote(data.PageDataRequest{Route: data.Route{Kind: "product", Path: "shirt"}, PerPage: 24})
	for _, v := range page.Product.Variants {
		want := any(nil)
		if v.ID == fmt.Sprint(c.small) {
			want = "slim"
		}
		if got := field(v.Metafields, "custom", "fit")["value"]; got != want {
			t.Fatalf("variant %s fit: %#v, want %#v", v.ID, got, want)
		}
	}

	// Declared dynamic sources resolve here too: an object page and its public fields.
	exec(`INSERT INTO commerce.metaobject_definitions(id,type,name,storefront_access) VALUES(1,'guide','Guide','public_read')`)
	exec(`INSERT INTO commerce.custom_field_definitions(id,definition_id,key,name,value_type,public) VALUES(1,1,'copy','Copy','single_line_text_field',true),(2,1,'memo','Memo','single_line_text_field',false)`)
	exec(`INSERT INTO commerce.metaobject_entries(id,definition_id,handle,status,values_json) VALUES(1,1,'fit-notes','active','{"copy":"Runs small","memo":"supplier"}')`)
	plan := &refs.DataPlan{Version: 1, Selections: []refs.DataSelection{
		{Root: refs.Ref{Kind: "metaobject", ID: "current"}, Path: []refs.DataStep{{Key: "copy"}}},
		{Root: refs.Ref{Kind: "metaobject", ID: "current"}, Path: []refs.DataStep{{Key: "memo"}}},
	}}
	page = remote(data.PageDataRequest{Route: data.Route{Kind: "metaobject", Path: "guide/fit-notes"}, PerPage: 24, DataPlan: plan})
	if page.Metaobject == nil || page.Metaobject.URL != "/pages/guide/fit-notes" {
		t.Fatalf("object page: %+v", page.Metaobject)
	}
	entry := asMap(page.CustomBindings["metaobject"])
	if asMap(entry["copy"])["value"] != "Runs small" || entry["memo"] != nil {
		t.Fatalf("metaobject bindings: %#v", entry)
	}
	missing := remote(data.PageDataRequest{Route: data.Route{Kind: "metaobject", Path: "guide/nope"}, PerPage: 24, DataPlan: plan})
	if missing.Route.Found || missing.Metaobject != nil || !reflect.DeepEqual(asMap(missing.CustomBindings["metaobject"]), map[string]any(nil)) {
		t.Fatalf("a missing entry is not found: %+v %#v", missing.Route, missing.CustomBindings["metaobject"])
	}
}
