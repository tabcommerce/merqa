package commerceread

import (
	"errors"
	"net/url"
	"slices"
	"testing"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestDiscoveryIntersection(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(twoMarkets)
	p := s.Variable("Hat", "hat", "Color", "Red", "Blue", "Private")
	red := s.Variant(p, "Red", "12", "publish")
	blue := s.Variant(p, "Blue", "20", "publish")
	s.Variant(p, "Private", "20", "private")
	s.Exec("UPDATE commerce.product_variants SET stock_status='outofstock' WHERE id=$1", red)
	s.Exec(`INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable) VALUES
 ('variant','x','weight','Weight','number_decimal',false,true,true),
 ('product','x','material','Material','single_line_text_field',true,true,true),
 ('variant','x','wash','Wash','boolean',false,true,true)`)
	s.Exec(`INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) VALUES
 ($1,'variant',$2,'{"x":{"weight":1.5,"wash":false}}'),($1,'variant',$3,'{"x":{"weight":3,"wash":true}}'),($1,'product',$4,'{"x":{"material":["Wool","Cotton","Cotton"]}}')`, s.ID, red, blue, p)
	s.Exec(`INSERT INTO commerce.store_settings(checkout_settings) VALUES('{"discovery":{"filters":[{"key":"option:color"},{"key":"availability"},{"key":"metafield:variant:x.weight","label":"Size"},{"key":"price"},{"key":"metafield:product:x.material","label":"Fabric","labels":{"fr_FR":"Tissu"}},{"key":"metafield:variant:x.wash"}]}}') ON CONFLICT(singleton) DO UPDATE SET checkout_settings=excluded.checkout_settings`)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,'metafield_definition',id,'fr','fr_FR','name',CASE key WHEN 'weight' THEN 'Poids' ELSE 'Matière' END,repeat('a',64),gen_random_uuid() FROM commerce.native_field_definitions WHERE key IN ('weight','material')`, s.ID)
	reader := Reader{DB: db}
	query := func(fs ...data.ProductFilter) *data.ProductQueryResult {
		r, e := reader.Query(t.Context(), s.ID, data.Context{Market: "fr", Locale: "fr_FR"}, data.ProductQuery{Filters: fs})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	color := data.ProductFilter{Key: "option:color", Values: []string{"red"}}
	stock := data.ProductFilter{Key: "availability", Values: []string{"1"}}
	weight := data.ProductFilter{Key: "metafield:variant:x.weight", Min: "2"}
	for _, f := range []data.ProductFilter{stock, weight, {Key: "price", Min: "7"}, {Key: "metafield:variant:x.wash", Values: []string{"1"}}} {
		r := query(color, f)
		if r.Total != 0 || len(r.Facets) != 6 || len(r.Facets[0].Values) != 2 {
			t.Fatalf("%v: %+v", f, r.Facets)
		}
		for _, v := range r.Facets[0].Values {
			if v.Value == "Red" && v.Count != 0 || v.Value == "Blue" && v.Count != 1 || v.Value == "Private" {
				t.Fatal(v)
			}
		}
	}
	all := query()
	if all.Facets[1].Type != "list" || all.Facets[1].Values[0].Value != "1" || all.Facets[1].Values[0].Label != "En stock" || len(all.Facets[5].Values) != 2 || all.Facets[5].Values[0].Value != "1" || all.Facets[5].Values[1].Value != "0" {
		t.Fatal(all.Facets)
	}
	if query(color, data.ProductFilter{Key: "metafield:variant:x.wash", Values: []string{"0"}}).Total != 1 {
		t.Fatal("false selection")
	}
	color.Values = append(color.Values, "Blue")
	r := query(color, stock, weight, data.ProductFilter{Key: "metafield:product:x.material", Values: []string{"Cotton"}})
	if r.Total != 1 || r.Facets[3].Min != "10.00" || r.Facets[4].Label != "Tissu" || r.Facets[2].Label != "Poids" || r.Facets[5].Label != "Wash" || len(r.Facets[4].Values) != 2 || r.Facets[5].Type != "boolean" {
		t.Fatal(r.Facets)
	}
	checkIndex := func() {
		t.Helper()
		// Independently expand the fixture's scalar and list values in both directions.
		if n := s.ID64(`WITH expected AS (
 SELECT DISTINCT d.id,$1::bigint,CASE WHEN d.owner_type='variant' THEN m.owner_id ELSE 0 END,x.val,CASE WHEN d.value_type IN ('number_integer','number_decimal') THEN x.val::numeric END
 FROM commerce.native_field_definitions d JOIN commerce.native_metafield_documents m USING(owner_type)
 CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN d.is_list THEN m.values_json->'x'->d.key ELSE jsonb_build_array(m.values_json->'x'->d.key) END) x(val)
 WHERE d.filterable AND x.val IS NOT NULL
 ), delta AS ((TABLE expected EXCEPT TABLE commerce.metafield_filter_values) UNION ALL (TABLE commerce.metafield_filter_values EXCEPT TABLE expected)) SELECT count(*) FROM delta`, p); n != 0 {
			t.Fatal("index drift", n)
		}
	}
	checkIndex()
	s.Exec("UPDATE commerce.native_field_definitions SET filterable=false,public_read=false WHERE key='weight'")
	for _, key := range []string{"unknown", "brand", weight.Key} {
		_, err := reader.Query(t.Context(), s.ID, data.Context{Market: "us"}, data.ProductQuery{Filters: []data.ProductFilter{{Key: key, Values: []string{"1"}}}})
		var e *storeapi.Error
		if !errors.As(err, &e) || e.Status != 400 || e.Code != "merqa_bad_filter" {
			t.Fatal(key, err)
		}
	}
	checkIndex()
}

func TestDiscoveryLiteralCommaAndTranslations(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(twoMarkets)
	s.Exec(`INSERT INTO commerce.store_settings(checkout_settings) VALUES('{"discovery":{"filters":[{"key":"option:颜色 类型"}]}}') ON CONFLICT(singleton) DO UPDATE SET checkout_settings=excluded.checkout_settings`)
	p := s.Variable("Hat", "hat", "颜色 类型", "Red, dark", "Blue")
	v := s.Variant(p, "Red, dark", "12", "publish")
	s.Exec("UPDATE commerce.product_variants SET title='Red, dark' WHERE id=$1", v)
	s.Variant(p, "Blue", "10", "publish")
	p2 := s.Variable("Cap", "cap", "颜色 类型", "Red")
	s.Variant(p2, "Red", "15", "publish")
	s.Exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,k,i,'fr','fr_FR','name',v,repeat('a',64),gen_random_uuid() FROM (
 SELECT 'product_option' k,id i,'Couleur' v FROM commerce.product_options WHERE product_id=$2
 UNION ALL SELECT 'product_option_value',id,'Rouge sombre' FROM commerce.product_option_values WHERE name='Red, dark') t`, s.ID, p)
	reader := Reader{DB: db}
	for raw, n := range map[string]int{"Red, dark": 1, "red,blue": 2} {
		r, e := reader.Query(t.Context(), s.ID, data.Context{Market: "fr", Locale: "fr_FR"}, data.ProductQuery{Filters: []data.ProductFilter{{Key: "option:颜色 类型", Values: []string{raw}}}})
		if e != nil || r.Total != n || r.Facets[0].Label != "Couleur" {
			t.Fatal(e, r)
		}
		if n == 1 && (r.Products[0].Title != "Hat" || r.Products[0].Variants[0].Title != "Rouge sombre" || r.Products[0].Options[0].Values[0] != "Rouge sombre" || r.Products[0].Options[0].ValueIDs[0] == "" || r.Facets[0].Values[0].Value != "Red, dark" || r.Facets[0].Values[0].Label != "Rouge sombre") {
			t.Fatal(r.Facets, r.Products[0].Options)
		}
		if o := r.Products[0].Options[0]; n == 1 && (o.Name != "Couleur" || o.SourceName != "颜色 类型" || !slices.Equal(o.SourceValues, []string{"Red, dark", "Blue"})) {
			t.Fatalf("option source names: %+v", o)
		}
	}
}

func TestStaleDiscoveryConfiguration(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	p := s.Product("Hat", "hat", "10")
	cid := s.ID64(`INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES('Summer','summer','manual',true) RETURNING id`)
	s.Exec(`INSERT INTO commerce.collection_products(product_id,collection_id,position,manual) VALUES($1,$2,1,true)`, p, cid)
	s.Exec(`INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,filterable) VALUES
 ('product','x','hidden','Hidden','single_line_text_field',false,false,false),
 ('product','x','disabled','Disabled','single_line_text_field',false,true,false)`)
	s.Exec(`INSERT INTO commerce.store_settings(checkout_settings) VALUES('{"discovery":{"filters":[{"key":"option:removed"},{"key":"price"},{"key":"metafield:product:x.hidden"},{"key":"metafield:product:x.disabled"},{"key":"metafield:variant:x.deleted"},{"key":"availability"}]}}') ON CONFLICT(singleton) DO UPDATE SET checkout_settings=excluded.checkout_settings`)
	reader := Reader{DB: db}
	for _, route := range []data.Route{{Kind: "collection", Path: "summer"}, {Kind: "search"}} {
		req := data.PageDataRequest{Route: route, Query: &data.ProductQuery{}}
		if route.Kind == "search" {
			req.Query.Search = "Hat"
		}
		page, err := reader.Page(t.Context(), s.ID, data.Context{}, req)
		if err != nil || page.Collection == nil || page.Collection.ProductCount != 1 {
			t.Fatal(route, err, page)
		}
		facets := page.Collection.Facets
		if len(facets) != 2 || facets[0].Key != "price" || facets[1].Key != "availability" {
			t.Fatal(route, facets)
		}
		for _, name := range []string{"filter.v.option.removed", "filter.p.m.x.hidden", "filter.p.m.x.disabled", "filter.v.m.x.deleted"} {
			req.Query.Filters = storefront.CatalogQuery(url.Values{name: {"value"}}).Filters
			_, err = reader.Page(t.Context(), s.ID, data.Context{}, req)
			var e *storeapi.Error
			if !errors.As(err, &e) || e.Status != 400 || e.Code != "merqa_bad_filter" {
				t.Fatal(route, name, err)
			}
		}
	}
}

func TestDiscoveryWindowBoundaries(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO commerce.products(title,slug,status,product_kind,regular_price) SELECT 'Fixture '||i,'fixture-'||i,'active','simple',i FROM generate_series(1,5001)i`)
	reader := Reader{DB: db}
	run := func(query data.ProductQuery) (*data.ProductQueryResult, error) {
		return reader.Query(t.Context(), s.ID, data.Context{}, query)
	}
	r, e := run(data.ProductQuery{})
	if e != nil || r.FiltersAvailable || r.FiltersUnavailableReason != "collection_limit" || len(r.Facets) != 0 || r.Total != 5001 {
		t.Fatal(e, r)
	}
	q := data.ProductQuery{Filters: []data.ProductFilter{{Key: "price", Min: "1000"}}}
	_, e = run(q)
	var se *storeapi.Error
	if !errors.As(e, &se) || se.Code != "merqa_filters_unavailable" {
		t.Fatal(e)
	}
	q.Search = "Fixture"
	r, e = run(q)
	if e != nil || !r.FiltersAvailable || !r.ResultsLimited || r.ResultsLimit != 1000 || r.Total != 1 || r.Facets[1].Max != "1000.00" {
		t.Fatal(e, r)
	}
}

func TestUnpricedVariantDiscovery(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(nativefixture.USMarket)
	id := s.Variable("Hat", "hat", "Size", "No price", "Priced")
	s.Exec("UPDATE commerce.products SET regular_price=3 WHERE id=$1", id)
	missing := s.Variant(id, "No price", "1", "publish")
	s.Variant(id, "Priced", "12", "publish")
	s.Exec("UPDATE commerce.product_variants SET regular_price=NULL WHERE id=$1", missing)
	cid := s.ID64(`INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES('Summer','summer','manual',true) RETURNING id`)
	s.Exec(`INSERT INTO commerce.collection_products(product_id,collection_id,position,manual) VALUES($1,$2,1,true)`, id, cid)
	s.Exec(`INSERT INTO commerce.store_settings(checkout_settings) VALUES('{"discovery":{"filters":[{"key":"availability"},{"key":"price"},{"key":"option:size"}]}}') ON CONFLICT(singleton) DO UPDATE SET checkout_settings=excluded.checkout_settings`)
	reader := Reader{DB: db}
	for _, q := range []data.ProductQuery{{Collection: cid}, {Search: "Hat"}} {
		check := func(want int, filters ...data.ProductFilter) *data.ProductQueryResult {
			t.Helper()
			q.Filters = filters
			r, err := reader.Query(t.Context(), s.ID, data.Context{Market: "us", Locale: "en_US"}, q)
			if err != nil || int(r.Total) != want {
				t.Fatalf("query %+v: %v %+v", q, err, r)
			}
			return r
		}
		r := check(1)
		if r.Facets[1].Min != "12.00" || r.Facets[1].Max != "12.00" || r.Products[0].PriceMin != 1200 {
			t.Fatal(r.Facets)
		}
		noPrice := data.ProductFilter{Key: "option:size", Values: []string{"No price"}}
		check(0, noPrice, data.ProductFilter{Key: "availability", Values: []string{"1"}})
		check(1, noPrice, data.ProductFilter{Key: "availability", Values: []string{"0"}})
		check(0, data.ProductFilter{Key: "price", Max: "5"})
		s.Exec("UPDATE commerce.product_variants SET regular_price=NULL WHERE product_id=$1", id)
		r = check(1)
		if r.Products[0].InStock || r.Facets[1].Min != "" || r.Facets[1].Max != "" {
			t.Fatal(r.Facets)
		}
		check(0, data.ProductFilter{Key: "price", Min: "0"})
		s.Exec("UPDATE commerce.product_variants SET regular_price=12 WHERE product_id=$1 AND id<>$2", id, missing)
	}
}
