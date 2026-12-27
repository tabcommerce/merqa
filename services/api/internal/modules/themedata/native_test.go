package themedata

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/runtime"
	"tabcommerce.io/domain/commerce/nativesource"
	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
)

type catalog struct {
	mug, shirt, small, large, draft                     int64
	kitchen, summer, about, journal, post, menu, banner int64
}

// seed writes one store's own catalog, content, navigation and reviews. The store has no connection row.
func seed(t *testing.T, db *pgxpool.Pool, store uuid.UUID) catalog {
	t.Helper()
	ctx := t.Context()
	var c catalog
	one := func(dest *int64, sql string, args ...any) {
		t.Helper()
		if err := db.QueryRow(ctx, sql, args...).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.store_settings(currency,price_decimals) VALUES('EUR',2)`)
	one(&c.mug, `INSERT INTO commerce.products(title,slug,product_kind,status,sku,regular_price,sale_price,description,created_at)
		VALUES('Mug','mug','simple','active','MUG-1',12.5,9.99,'<p>Stoneware</p>',now()-interval '2 days') RETURNING id`)
	exec(`WITH f AS (INSERT INTO commerce.media_files(url,mime_type,alt_text,width,height)
 VALUES ('https://cdn.example.test/mug.png','image/png','A mug',800,600) RETURNING id)
 INSERT INTO commerce.product_media SELECT $1,id,1 FROM f`, c.mug)
	one(&c.shirt, `INSERT INTO commerce.products(title,slug,product_kind,status,created_at) VALUES('Shirt','shirt','variable','active',now()-interval '1 day') RETURNING id`)
	exec(`SELECT commerce.replace_product_options($1,'[{"name":"Size","options":["S","L","XL"]}]')`, c.shirt)
	one(&c.small, `WITH v AS (INSERT INTO commerce.product_variants(product_id,sku,regular_price,position,status,stock_status) VALUES($1,'SHIRT-S',20,1,'publish','instock') RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v CROSS JOIN commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id WHERE o.product_id=$1 AND x.name='S' RETURNING variant_id`, c.shirt)
	one(&c.large, `WITH v AS (INSERT INTO commerce.product_variants(product_id,sku,regular_price,position,status,stock_status) VALUES($1,'SHIRT-L',24,2,'publish','outofstock') RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v CROSS JOIN commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id WHERE o.product_id=$1 AND x.name='L' RETURNING variant_id`, c.shirt)
	exec(`WITH v AS (INSERT INTO commerce.product_variants(product_id,sku,regular_price,position,status) VALUES($1,'SHIRT-XL',30,3,'private') RETURNING id)
 INSERT INTO commerce.variant_option_values SELECT v.id,o.id,x.id FROM v CROSS JOIN commerce.product_options o JOIN commerce.product_option_values x ON x.option_id=o.id WHERE o.product_id=$1 AND x.name='XL' RETURNING variant_id`, c.shirt)
	one(&c.draft, `INSERT INTO commerce.products(title,slug,product_kind,status,regular_price) VALUES('Draft mug','draft-mug','simple','draft',5) RETURNING id`)
	one(&c.kitchen, `INSERT INTO commerce.collections(title,slug,mode) VALUES('Kitchen','kitchen','manual') RETURNING id`)
	exec(`INSERT INTO commerce.collection_products(product_id,collection_id,position) VALUES($1,$2,1)`, c.mug, c.kitchen)
	one(&c.summer, `INSERT INTO commerce.collections(title,slug,mode) VALUES('Summer','summer','manual') RETURNING id`)
	exec(`INSERT INTO commerce.collection_products(collection_id,product_id,position) VALUES($1,$2,1), ($1,$3,2)`, c.summer, c.shirt, c.draft)
	one(&c.about, `INSERT INTO commerce.content_entries(kind,title,slug,status,body_html) VALUES('page','About','about','publish','<p>Since 2020</p>') RETURNING id`)
	exec(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('page','Internal','internal','private')`)
	one(&c.journal, `INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES('blog','Journal','journal','publish') RETURNING id`)
	one(&c.post, `INSERT INTO commerce.content_entries(kind,blog_id,title,slug,status,author_name) VALUES('article',$1,'First post','first-post','publish','Ana') RETURNING id`, c.journal)
	// The Admin's menu editor stores a flat list: each item names its parent by key and carries its link.
	one(&c.menu, `INSERT INTO commerce.menus(title,handle,items) VALUES('Main','main',$1::jsonb) RETURNING id`, fmt.Sprintf(
		`[{"id":1,"key":"shop","parent_key":"","title":"Shop","kind":"custom","url":"/collections/all"},
		  {"id":2,"key":"mug","parent_key":"shop","title":"The mug","kind":"product","resource_id":%d,"url":"/products/mug"},
		  {"id":3,"key":"gone","parent_key":"shop","title":"Gone","kind":"product","resource_id":%d,"url":"/products/draft-mug"},
		  {"id":4,"key":"about","parent_key":"","title":"About us","kind":"page","resource_id":%d,"url":"/pages/about"},
		  {"id":5,"key":"bad","parent_key":"","title":"Bad","kind":"custom","url":"javascript:alert(1)"}]`, c.mug, c.draft, c.about))
	one(&c.banner, `INSERT INTO commerce.media_files(url,alt_text,mime_type,width,height) VALUES('/media/banner.png','Banner','image/png',1200,400) RETURNING id`)
	source := nativesource.ID(store)
	var review int64
	one(&review, `INSERT INTO commerce.review_records(source_id,product_id,rating,body,title,author,author_email,verified,status,created_at)
		VALUES($1,$2,5,'Keeps coffee warm','Great','Jane Doe','jane@example.test',true,'approved',now()-interval '1 hour') RETURNING id`, source, c.mug)
	exec(`INSERT INTO commerce.review_records(source_id,product_id,parent_id,rating,body,author,status,merchant_reply) VALUES($1,$2,$3,0,'Thank you','Shop','approved',true)`, source, c.mug, review)
	exec(`INSERT INTO commerce.review_records(source_id,product_id,rating,body,author,status,created_at)
		VALUES($1,$2,4,'Solid','Sam','approved',now()-interval '1 day'), ($1,$2,1,'Awaiting moderation','Troll','unapproved',now())`, source, c.mug)
	return c
}

func TestThemeDataIsProjectedFromTheStoresOwnRows(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	peerDB := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peerDB)
	if _, err := peerDB.Exec(ctx, `SELECT setval('commerce.products_id_seq',1000),setval('commerce.collections_id_seq',1000)`); err != nil {
		t.Fatal(err)
	}
	c := seed(t, db, store)
	foreign := seed(t, peerDB, other)
	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})
	id := func(n int64) string { return fmt.Sprint(n) }

	// A product page: the store's own money, the sale price with what it is reduced from, public reviews.
	page, err := s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}, PerPage: 24})
	if err != nil {
		t.Fatal(err)
	}
	p := page.Product
	if !page.Route.Found || p == nil || p.ID != id(c.mug) || p.URL != "/products/mug" || p.Type != "simple" || p.PriceMin != 999 || p.PriceMax != 999 || !p.OnSale ||
		p.CompareAtMin == nil || *p.CompareAtMin != 1250 || !p.InStock || len(p.Variants) != 1 || p.Variants[0].ID != id(c.mug) || p.Variants[0].SKU != "MUG-1" ||
		len(p.Images) != 1 || p.Images[0].Src != "https://cdn.example.test/mug.png" || len(p.Collections) != 1 || p.Collections[0].Title != "Kitchen" {
		t.Fatalf("product page: %+v", p)
	}
	if shop := page.Shop; shop.Currency != "EUR" || shop.CurrencyDecimals != 2 || shop.CurrencySymbol != "€" || shop.Locale != "en_US" || shop.URLPrefix != "" || shop.Name == "" {
		t.Fatalf("shop: %+v", shop)
	}
	r := p.Reviews
	if r == nil || r.Total != 2 || r.Count != 2 || r.Average != 4.5 || r.RatingCounts["5"] != 1 || r.RatingCounts["1"] != 0 || !r.Allowed || len(r.Items) != 2 ||
		r.Items[0].Reviewer != "Jane D." || r.Items[0].Text != "Keeps coffee warm" || !r.Items[0].Verified || len(r.Items[0].Replies) != 1 || r.Items[0].Replies[0].Text != "Thank you" || r.Items[1].Reviewer != "Sam" {
		t.Fatalf("product reviews: %+v", r)
	}

	// The home page with the theme's references: each resolved from its own table, hidden ones left out.
	page, err = s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "index"}, CollectionProducts: 4, PerPage: 24, Refs: []data.Ref{
		{Kind: "product", ID: id(c.shirt)}, {Kind: "product", ID: id(c.draft)}, {Kind: "product", ID: id(foreign.mug)}, {Kind: "collection", ID: id(c.summer)},
		{Kind: "page", ID: id(c.about)}, {Kind: "blog", ID: id(c.journal)}, {Kind: "menu", ID: id(c.menu)}, {Kind: "image", ID: id(c.banner)}}})
	if err != nil {
		t.Fatal(err)
	}
	res := page.Resources
	if !page.Route.Found || page.Product != nil || len(res.Products) != 1 || len(res.Collections) != 1 || len(res.Pages) != 1 || len(res.Blogs) != 1 || len(res.Menus) != 1 || len(res.Images) != 1 {
		t.Fatalf("resources: %+v", res)
	}
	shirt := res.Products[0]
	if shirt.ID != id(c.shirt) || shirt.Type != "variable" || shirt.PriceMin != 2000 || shirt.PriceMax != 2400 || !shirt.InStock || len(shirt.Variants) != 2 ||
		shirt.Variants[0].ID != id(c.small) || shirt.Variants[0].Title != "S" || !shirt.Variants[0].InStock || shirt.Variants[1].InStock ||
		len(shirt.Options) != 1 || strings.Join(shirt.Options[0].Values, ",") != "S,L" {
		t.Fatalf("variable product: %+v", shirt)
	}
	if col := res.Collections[0]; col.URL != "/collections/summer" || col.ProductCount != 1 || len(col.Products) != 1 || col.Products[0].ID != id(c.shirt) {
		t.Fatalf("collection: %+v", col)
	}
	if res.Pages[0].URL != "/pages/about" || res.Pages[0].ContentHTML != "<p>Since 2020</p>" || res.Blogs[0].ArticleCount != 1 || res.Blogs[0].Articles[0].URL != "/blogs/journal/first-post" || res.Images[0].Src != "/media/banner.png" {
		t.Fatalf("content: %+v %+v %+v", res.Pages, res.Blogs, res.Images)
	}
	menu := res.Menus[0]
	if menu.Handle != "main" || len(menu.Items) != 2 || menu.Items[0].URL != "/collections/all" || len(menu.Items[0].Items) != 1 || menu.Items[0].Items[0].URL != "/products/mug" || menu.Items[1].URL != "/pages/about" {
		t.Fatalf("menu: %+v", menu)
	}

	// Content routes, and a route without a resource.
	for path, want := range map[string]string{"pages/about": "page", "blogs/journal": "blog", "blogs/journal/first-post": "article", "pages/internal": "", "blogs/journal/missing": "", "blogs/other/first-post": "", "blogs/about": "", "pages/journal": "", "about": ""} {
		page, err = s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "page", Path: path}})
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		switch {
		case page.Article != nil:
			got = "article"
		case page.Blog != nil:
			got = "blog"
		case page.Page != nil:
			got = "page"
		}
		// The template follows the answered kind.
		if got != want || page.Route.Found != (want != "") || (want != "" && page.Route.Kind != want) {
			t.Fatalf("content route %s: %s as %s found=%v", path, got, page.Route.Kind, page.Route.Found)
		}
	}
	if page, err = s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "draft-mug"}}); err != nil || page.Route.Found || page.Product != nil {
		t.Fatalf("draft product page: %+v %v", page, err)
	}

	// Product queries: the whole shop, a search, a category, a collection, a price filter.
	all, err := s.Products(ctx, store, data.Context{}, data.ProductQuery{Sort: "price-ascending"})
	if err != nil || all.Total != 2 || all.Pages != 1 || len(all.Products) != 2 || all.Products[0].ID != id(c.mug) || all.Products[1].ID != id(c.shirt) || len(all.Facets) < 2 || all.Facets[1].Min != "9.99" || all.Facets[1].Max != "24.00" {
		t.Fatalf("all products: %+v %v", all, err)
	}
	for name, q := range map[string]data.ProductQuery{
		"search":     {Search: "hirt"},
		"prefix":     {Search: "shi", Prefix: true},
		"sku search": {Search: "SHIRT-L"},
		"collection": {Collection: c.summer},
		"price":      {Filters: []data.ProductFilter{{Key: "price", Min: "15"}}},
	} {
		got, err := s.Products(ctx, store, data.Context{}, q)
		if err != nil || got.Total != 1 || len(got.Products) != 1 || got.Products[0].ID != id(c.shirt) {
			t.Fatalf("%s: %+v %v", name, got, err)
		}
	}
	if got, err := s.Products(ctx, store, data.Context{}, data.ProductQuery{Collection: c.kitchen}); err != nil || got.Total != 1 || got.Products[0].ID != id(c.mug) {
		t.Fatalf("category: %+v %v", got, err)
	}
	if got, err := s.Products(ctx, store, data.Context{}, data.ProductQuery{Search: "hirt", Prefix: true}); err != nil || got.Total != 0 {
		t.Fatalf("prefix search matched inside a title: %+v %v", got, err)
	}
	if got, err := s.Products(ctx, store, data.Context{}, data.ProductQuery{Collection: foreign.kitchen}); err != nil || got.Total != 0 || len(got.Products) != 0 {
		t.Fatalf("another store's category: %+v %v", got, err)
	}

	// Reviews: approved ones only, by rating; nothing of a product a shopper cannot see, and no media.
	list, err := s.Reviews(ctx, store, data.ReviewRequest{ProductID: c.mug, Rating: 4})
	if err != nil || list.Total != 1 || len(list.Items) != 1 || list.Items[0].Reviewer != "Sam" || list.Items[0].Status != "" || list.Items[0].ProductName != "Mug" || list.Average != 4.5 || list.Pages != 1 {
		t.Fatalf("reviews: %+v %v", list, err)
	}
	if list, err = s.Reviews(ctx, store, data.ReviewRequest{ProductID: foreign.mug}); err != nil || list.Total != 0 || list.Items == nil || len(list.Items) != 0 || list.ReviewsAllowed {
		t.Fatalf("another store's product reviews: %+v %v", list, err)
	}
	if list, err = s.Reviews(ctx, store, data.ReviewRequest{ProductID: c.mug, MediaOnly: true}); err != nil || len(list.Items) != 0 || !list.ReviewsAllowed {
		t.Fatalf("media reviews: %+v %v", list, err)
	}

	// A market language of the store's directory prefixes every URL; one the directory lacks is refused.
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[{"id":"home","name":"Home","primary":true,"active":true,"countries":[],"currency":"EUR","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US","fr_FR"]}]')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO store_runtime(directory) VALUES($1::jsonb) ON CONFLICT(singleton) DO UPDATE SET directory=excluded.directory`,
		`{"markets":[{"id":"home","name":"Home","primary":true,"countries":[],"currency":"EUR","languages":["en_US","fr_FR"],"paths":[{"locale":"en_US","prefix":""},{"locale":"fr_FR","prefix":"/fr"}]}]}`); err != nil {
		t.Fatal(err)
	}
	page, err = s.Page(ctx, store, data.Context{Market: "home", Locale: "fr_FR"}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}})
	if err != nil || page.Shop.Market != "home" || page.Shop.URLPrefix != "/fr" || page.Shop.Locale != "fr_FR" || page.Product.URL != "/fr/products/mug" || page.Product.PriceMin != 999 {
		t.Fatalf("market language: %+v %v", page, err)
	}
	// Built-in filters read in the requested language, not the store's own.
	if got, err := s.Products(ctx, store, data.Context{Market: "home", Locale: "fr_FR"}, data.ProductQuery{}); err != nil || len(got.Facets) < 2 ||
		got.Facets[1].Label != "Prix" || got.Facets[0].Label != "Disponibilité" || got.Facets[0].Values[0].Label != "En stock" {
		t.Fatalf("filter labels in the market language: %+v %v", got, err)
	}
	if _, err = s.Page(ctx, store, data.Context{Market: "elsewhere", Locale: "en_US"}, data.PageDataRequest{Route: data.Route{Kind: "index"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown market: %v", err)
	}
}

func TestThemeDataCatalogPrices(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	c := seed(t, db, store)
	if _, err := db.Exec(ctx, `INSERT INTO store_markets(markets) VALUES('[
		{"id":"home","name":"Home","primary":true,"active":true,"currency":"EUR","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"]},
		{"id":"fr","name":"France","parent_id":"home","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"1","rounding":"none","languages":["fr_FR"],"inheritance":{"catalogs":"custom"}}]');
		INSERT INTO store_runtime(directory) VALUES('{"markets":[
			{"id":"home","name":"Home","primary":true,"currency":"EUR","languages":["en_US"],"paths":[{"locale":"en_US","prefix":""}]},
			{"id":"fr","name":"France","currency":"EUR","languages":["fr_FR"],"paths":[{"locale":"fr_FR","prefix":"/fr"}]}]}')
			ON CONFLICT(singleton) DO UPDATE SET directory=excluded.directory;
		INSERT INTO commerce.catalog_settings DEFAULT VALUES;
		SELECT commerce.replace_catalogs('[{"id":"retail","name":"Retail","currency":"EUR","currency_decimals":2,"selection":"all","market_ids":["fr"]}]')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `WITH price AS (
		INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor,compare_at_minor)
		SELECT 'retail',id,950,1190 FROM commerce.sale_items WHERE product_id=$1
		RETURNING catalog_id,sale_item_id)
		INSERT INTO commerce.catalog_price_tiers(catalog_id,sale_item_id,minimum_quantity,price_minor)
		SELECT p.catalog_id,p.sale_item_id,t.qty,t.price FROM price p CROSS JOIN (VALUES (6,790),(3,850)) t(qty,price)`, c.mug); err != nil {
		t.Fatal(err)
	}

	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})
	page, err := s.Page(ctx, store, data.Context{Market: "fr", Locale: "fr_FR"}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}})
	if err != nil || page.Product == nil || len(page.Product.Variants) != 1 {
		t.Fatalf("catalog preview: %+v %v", page, err)
	}
	v := page.Product.Variants[0]
	want := []data.QuantityPrice{{MinimumQuantity: 3, Price: 850}, {MinimumQuantity: 6, Price: 790}}
	if v.Price != 950 || v.CompareAtPrice == nil || *v.CompareAtPrice != 1190 || !slices.Equal(v.QuantityPrices, want) {
		t.Fatalf("catalog preview lost the market prices: %+v", v)
	}
}

// A store with an empty catalog answers every projection with empty lists, never an error or sample data.
func TestThemeDataOfAnEmptyCatalog(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})
	page, err := s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "shop"}, Refs: []data.Ref{{Kind: "product", ID: "7"}, {Kind: "menu", ID: "3"}}, PerPage: 24})
	if err != nil {
		t.Fatal(err)
	}
	res := page.Resources
	if !page.Route.Found || page.Collection == nil || page.Collection.ProductCount != 0 || page.Collection.Products == nil || len(page.Collection.Products) != 0 ||
		res.Products == nil || res.Collections == nil || res.Pages == nil || res.Menus == nil || res.Images == nil || res.Blogs == nil ||
		len(res.Products)+len(res.Collections)+len(res.Pages)+len(res.Menus)+len(res.Images)+len(res.Blogs) != 0 {
		t.Fatalf("empty shop page: %+v", page)
	}
	// A store that never saved settings shows the settings form's defaults.
	if page.Shop.Currency != "USD" || page.Shop.CurrencyDecimals != 2 || page.Shop.Locale != "en_US" {
		t.Fatalf("default shop: %+v", page.Shop)
	}
	if page, err = s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "sample-shirt"}}); err != nil || page.Route.Found || page.Product != nil {
		t.Fatalf("product page of an empty catalog: %+v %v", page, err)
	}
	got, err := s.Products(ctx, store, data.Context{}, data.ProductQuery{})
	if err != nil || got.Total != 0 || got.Pages != 0 || got.Products == nil || len(got.Products) != 0 || got.Page != 1 {
		t.Fatalf("empty product query: %+v %v", got, err)
	}
	list, err := s.Reviews(ctx, store, data.ReviewRequest{ProductID: 7})
	if err != nil || list.Total != 0 || list.Items == nil || len(list.Items) != 0 || list.Page != 1 || list.RatingCounts["5"] != 0 {
		t.Fatalf("empty reviews: %+v %v", list, err)
	}
	dir, err := s.Directory(ctx, store)
	if err != nil || dir == nil || len(dir.Markets) != 0 {
		t.Fatalf("directory: %+v %v", dir, err)
	}
}

func TestPreviewSpecifications(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	c := seed(t, db, store)
	exec := func(sql string, args ...any) {
		if _, e := db.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read,position) VALUES
 ('product','x','fiber','Fiber','single_line_text_field',true,true,2),
 ('product','x','organic','Organic','boolean',false,true,1),
 ('product','x','internal','Secret','single_line_text_field',false,false,3),
 ('product','x','extra','Extra','single_line_text_field',false,true,NULL)`)
	exec(`INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) VALUES($1,'product',$2,'{"x":{"fiber":["Wool","Cotton"],"organic":false,"internal":"hidden","extra":"More"}}')`, store, c.shirt)
	exec(`INSERT INTO commerce.translation_fields(source_id, object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT $1,k,i,'','en_US',f,v,repeat('a',64),gen_random_uuid() FROM (
 SELECT 'product_option' k,id i,'name' f,'Dimension' v FROM commerce.product_options WHERE product_id=$2
 UNION ALL SELECT 'product_option_value',id,'name','Small' FROM commerce.product_option_values WHERE name='S'
 UNION ALL SELECT 'metafield_definition',id,'name','Bio' FROM commerce.native_field_definitions WHERE key='organic'
 UNION ALL SELECT 'metafield_value',commerce.translation_child_id(id,'Wool'),'label','Fleece' FROM commerce.native_field_definitions WHERE key='fiber') t`, store, c.shirt)
	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})
	page, e := s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "shirt"}})
	if e != nil {
		t.Fatal(e)
	}
	drop := storefront.ProductDrop(*page.Product, "")
	if fmt.Sprint(drop["options"]) != "[Dimension]" || page.Product.Variants[0].Options[0] != "Small" {
		t.Fatal(drop["options"])
	}
	specs := drop["specifications"].([]any)
	if len(specs) != 2 || specs[0].(map[string]any)["name"] != "Bio" || specs[0].(map[string]any)["value"] != false || fmt.Sprint(specs[1].(map[string]any)["value"]) != "[Fleece Cotton]" {
		t.Fatal(specs)
	}
}

func TestPreviewUnpricedVariants(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	c := seed(t, db, store)
	if _, err := db.Exec(ctx, "UPDATE commerce.products SET regular_price=4 WHERE id=$1", c.shirt); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.product_variants SET regular_price=NULL WHERE id=$1", c.small); err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})
	page, err := s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "shirt"}})
	if err != nil || page.Product == nil || len(page.Product.Variants) != 2 || page.Product.InStock || page.Product.PriceMin != 2400 || page.Product.PriceMax != 2400 {
		t.Fatal(err, page.Product)
	}
}

func TestThemeAvailabilitySubtractsPermanentHolds(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	c := seed(t, db, store)
	if _, err := db.Exec(ctx, "INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.products SET manage_stock=true WHERE id=$1", c.mug); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE commerce.product_variants SET manage_stock=true WHERE id=$1", c.small); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"INSERT INTO commerce.stock_owners(owner_id) VALUES($1),($2)",
		"INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,1,2),($2,1,2)",
		"INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at) VALUES($1,1,2,NULL),($2,1,2,NULL)",
	} {
		if _, err := db.Exec(ctx, query, c.mug, c.small); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})
	for _, slug := range []string{"mug", "shirt"} {
		page, err := s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: slug}, PerPage: 24})
		if err != nil || page.Product == nil || page.Product.InStock {
			t.Fatalf("%s availability: %+v %v", slug, page.Product, err)
		}
	}
}

func TestThemeAvailabilityIgnoresOfflineHolds(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	c := seed(t, db, store)
	if _, err := db.Exec(ctx, "INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(1,1,true),(2,2,false)"); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"UPDATE commerce.products SET manage_stock=true WHERE id=$1",
		"INSERT INTO commerce.stock_owners(owner_id) VALUES($1)",
		"INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES($1,1,1),($1,2,2)",
		"INSERT INTO commerce.stock_holds(owner_id,location_id,quantity) VALUES($1,2,2)",
	} {
		if _, err := db.Exec(ctx, stmt, c.mug); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db, Markets: runtime.New(runtime.Deps{DB: db}).Directory})
	page, err := s.Page(ctx, store, data.Context{}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}, PerPage: 24})
	if err != nil || page.Product == nil || !page.Product.InStock {
		t.Fatalf("offline hold consumed online stock: %v", err)
	}
}
