package commerceread

import (
	"strings"

	"errors"
	"strconv"
	"testing"

	"tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/modules/reviews"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

const twoMarkets = `[
 {"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"]},
 {"id":"fr","name":"France","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.5","rounding":"none","languages":["fr_FR"],"parent_id":"us",
  "inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}]`

func TestCatalogPagesReadTheStoresOwnTables(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	other := nativefixture.New(t, pgtest.IsolatedPool(t))
	other.Product("Elsewhere", "tee", "1.00")

	tee := s.Product("Tee", "tee", "20.00")
	s.Exec(`INSERT INTO commerce.media_files(id,url,alt_text,width,height,mime_type) VALUES(7,'https://cdn.test/tee.jpg','A tee',800,600,'image/jpeg')`)
	s.Exec(`INSERT INTO commerce.product_media VALUES($1,7,1)`, tee)
	s.Exec(`UPDATE commerce.products SET sale_price = 15, description = '<p>Soft</p>' WHERE id = $1`, tee)
	draft := s.Product("Draft", "draft", "9.00")
	s.Exec(`UPDATE commerce.products SET status = 'draft' WHERE id = $1`, draft)
	mug := s.Variable("Mug", "mug", "Size", "S", "L")
	small := s.Variant(mug, "S", "8.00", "publish")
	hidden := s.Variant(mug, "L", "1.00", "private")
	s.TrackVariant(small, 2)
	collection := s.ID64(`INSERT INTO commerce.collections(title, slug, mode, storefront_visible) VALUES ('Summer', 'summer', 'manual', true) RETURNING id`)
	s.Exec(`INSERT INTO commerce.collection_products(collection_id, product_id, position, manual) VALUES ($1, $2, 1, true), ($1, $3, 2, true)`, collection, mug, tee)
	backroom := s.ID64(`INSERT INTO commerce.collections(title, slug, mode, storefront_visible) VALUES ('Backroom', 'backroom', 'manual', false) RETURNING id`)
	s.Exec(`INSERT INTO commerce.collection_products(collection_id, product_id, position, manual) VALUES ($1, $2, 1, true)`, backroom, tee)
	about := s.ID64(`INSERT INTO commerce.content_entries(kind, title, slug, status, body_html) VALUES ('page', 'About', 'about', 'publish', '<p>Us</p>') RETURNING id`)
	blog := s.ID64(`INSERT INTO commerce.content_entries(kind, title, slug, status) VALUES ('blog', 'News', 'news', 'publish') RETURNING id`)
	s.Exec(`INSERT INTO commerce.content_entries(kind, blog_id, title, slug, status, body_html) VALUES ('article', $1, 'Hello', 'hello', 'publish', '<p>Hi</p>'), ('article', $1, 'Secret', 'secret', 'draft', '')`, blog)
	menu := s.ID64(`INSERT INTO commerce.menus(handle, title, items) VALUES ('main-menu', 'Main', jsonb_build_array(
	   jsonb_build_object('title', 'Home', 'type', 'home'),
	   jsonb_build_object('title', 'Summer', 'type', 'collection', 'resource_id', $1::bigint, 'items', jsonb_build_array(jsonb_build_object('title', 'Tee', 'type', 'product', 'resource_id', $2::bigint))),
	   jsonb_build_object('title', 'Gone', 'type', 'product', 'resource_id', $3::bigint),
	   jsonb_build_object('title', 'About', 'type', 'page', 'resource_id', $4::bigint),
	   jsonb_build_object('title', 'Docs', 'url', 'https://docs.example/'))) RETURNING id`, collection, tee, draft, about)
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)`, twoMarkets)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id, object_type, object_id, market_id, locale, field, value, source_digest, revision)
	        VALUES ($1, 'product', $2, '', 'fr_FR', 'slug', 'maillot', repeat('a', 64), gen_random_uuid()), ($1, 'product', $2, '', 'fr_FR', 'title', 'Maillot', repeat('a', 64), gen_random_uuid())`, s.ID, tee)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id, object_type, object_id, market_id, locale, field, value, source_digest, revision)
	        VALUES ($1, 'merqa_collection', $2, '', 'fr_FR', 'slug', 'ete', repeat('a', 64), gen_random_uuid()), ($1, 'merqa_collection', $2, '', 'fr_FR', 'title', 'Été', repeat('a', 64), gen_random_uuid())`, s.ID, collection)
	reader := Reader{DB: db}
	us, fr := data.Context{Market: "us", Locale: "en_US"}, data.Context{Market: "fr", Locale: "fr_FR"}

	page, err := reader.Page(ctx, s.ID, us, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "tee"}, RequestPath: "/products/tee",
		Refs: []data.Ref{{Kind: "menu", ID: strconv.FormatInt(menu, 10)}, {Kind: "page", ID: strconv.FormatInt(about, 10)}, {Kind: "collection", ID: strconv.FormatInt(collection, 10)}}, CollectionProducts: 4})
	if err != nil {
		t.Fatal(err)
	}
	p := page.Product
	if p == nil || p.Title != "Tee" || p.URL != "/products/tee" || p.PriceMin != 1500 || p.CompareAtMin == nil || *p.CompareAtMin != 2000 || !p.OnSale || !p.InStock || len(p.Images) != 1 || p.Images[0].Src != "https://cdn.test/tee.jpg" {
		t.Fatalf("product: %+v", p)
	}
	// A product names its visible collections, never a hidden one, and is related through the first.
	if len(p.Collections) != 1 || p.Collections[0] != (data.CollectionRef{ID: strconv.FormatInt(collection, 10), Handle: "summer", Title: "Summer", URL: "/collections/summer"}) {
		t.Fatalf("product collections: %+v", p.Collections)
	}
	if len(p.Related) != 1 || p.Related[0].Title != "Mug" {
		t.Fatalf("related products come from the product's collection: %+v", p.Related)
	}
	if page.Shop.Currency != "USD" || page.Shop.CurrencyDecimals != 2 || page.Shop.Market != "us" || len(page.Alternates) == 0 {
		t.Fatalf("shop and alternates: %+v %+v", page.Shop, page.Alternates)
	}
	items := page.Resources.Menus[0].Items
	if len(items) != 4 || items[0].URL != "/" || items[1].URL != "/collections/summer" || len(items[1].Items) != 1 || items[1].Items[0].URL != "/products/tee" || items[2].URL != "/pages/about" || items[3].URL != "https://docs.example/" {
		t.Fatalf("menu drops the link to a hidden product and resolves the rest: %+v", items)
	}
	if got := page.Resources.Collections[0]; len(got.Products) != 2 || got.Products[0].Title != "Mug" || got.ProductCount != 2 {
		t.Fatalf("referenced collection keeps its manual order: %+v", got)
	}
	if len(page.Resources.Pages) != 1 || page.Resources.Pages[0].ContentHTML != "<p>Us</p>" {
		t.Fatalf("pages: %+v", page.Resources.Pages)
	}

	// A market sells at its own rate, under its prefix, with its translated slug.
	page, err = reader.Page(ctx, s.ID, fr, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "maillot"}, RequestPath: "/products/maillot"})
	if err != nil {
		t.Fatal(err)
	}
	if p := page.Product; p == nil || p.Title != "Maillot" || p.URL != "/fr/products/maillot" || p.PriceMin != 750 || page.Shop.Currency != "EUR" {
		t.Fatalf("market product: %+v %+v", p, page.Shop)
	}
	if got := page.Product.Collections; len(got) != 1 || got[0].Handle != "ete" || got[0].Title != "Été" || got[0].URL != "/fr/collections/ete" {
		t.Fatalf("a product's collections are in the market's language: %+v", got)
	}
	page, err = reader.Page(ctx, s.ID, fr, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "tee"}, RequestPath: "/products/tee"})
	if err != nil || page.Route.Redirect != "/fr/products/maillot" {
		t.Fatalf("the store's own slug redirects to the translated one: %+v %v", page.Route, err)
	}

	// A private variant is never shown: the mug sells its published size only.
	page, err = reader.Page(ctx, s.ID, us, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "mug"}, RequestPath: "/products/mug"})
	if err != nil {
		t.Fatal(err)
	}
	if p := page.Product; p == nil || len(p.Variants) != 1 || p.Variants[0].ID != strconv.FormatInt(small, 10) || p.PriceMin != 800 || p.PriceMax != 800 || p.Variants[0].Options[0] != "S" {
		t.Fatalf("private variant %d leaked: %+v", hidden, p)
	}

	for path, kind := range map[string]string{"draft": "product", "nothing": "collection", "missing": "page"} {
		page, err = reader.Page(ctx, s.ID, us, data.PageDataRequest{Route: data.Route{Kind: kind, Path: path}, RequestPath: "/" + path + "/"})
		if err != nil || page.Route.Found || page.Product != nil {
			t.Fatalf("%s %s: %+v %v", kind, path, page, err)
		}
	}

	page, err = reader.Page(ctx, s.ID, us, data.PageDataRequest{Route: data.Route{Kind: "collection", Path: "summer"}, Query: &data.ProductQuery{Sort: "price-ascending"}})
	if err != nil || page.Collection == nil || len(page.Collection.Products) != 2 || page.Collection.Products[0].Title != "Mug" || len(page.Collection.Facets) < 2 {
		t.Fatalf("collection: %+v %v", page.Collection, err)
	}
	res, err := reader.Query(ctx, s.ID, us, data.ProductQuery{Search: "tee"})
	if err != nil || res.Total != 1 || res.Products[0].ID != strconv.FormatInt(tee, 10) {
		t.Fatalf("search stays in the store: %+v %v", res, err)
	}
	res, err = reader.Query(ctx, s.ID, us, data.ProductQuery{Filters: []data.ProductFilter{{Key: "price", Min: "10"}}})
	if err != nil || res.Total != 1 || res.Products[0].Title != "Tee" {
		t.Fatalf("price filter: %+v %v", res, err)
	}
	// Removed filter keys must fail closed.
	res, err = reader.Query(ctx, s.ID, us, data.ProductQuery{Filters: []data.ProductFilter{{Key: "standard:category", Values: []string{"1"}}}})
	var invalid *storeapi.Error
	if !errors.As(err, &invalid) || invalid.Status != 400 || invalid.Code != "merqa_bad_filter" {
		t.Fatalf("category filter: %+v %v", res, err)
	}

	page, err = reader.Page(ctx, s.ID, us, data.PageDataRequest{Route: data.Route{Kind: "page", Path: "blogs/news"}})
	if err != nil || page.Route.Kind != "blog" || page.Blog == nil || len(page.Blog.Articles) != 1 || page.Blog.Articles[0].URL != "/blogs/news/hello" {
		t.Fatalf("blog lists published articles only: %+v %v", page.Blog, err)
	}
	page, err = reader.Page(ctx, s.ID, us, data.PageDataRequest{Route: data.Route{Kind: "page", Path: "blogs/news/hello"}})
	if err != nil || page.Route.Kind != "article" || page.Article == nil || page.Article.ContentHTML != "<p>Hi</p>" || page.Blog == nil {
		t.Fatalf("article: %+v %v", page.Article, err)
	}

	sel, _ := markets.Find(&data.MarketDirectory{Markets: []data.Market{{ID: "fr", Paths: []data.MarketPath{{Locale: "fr_FR", Prefix: "/fr"}}}}}, "fr", "fr_FR")
	summary, _, err := reader.Sitemap(ctx, s.ID, sel, "", 0)
	if err != nil || summary.Counts["products"] != 2 || summary.Counts["pages"] != 2 || summary.Counts["articles"] != 2 {
		t.Fatalf("sitemap summary: %+v %v", summary, err)
	}
	_, entries, err := reader.Sitemap(ctx, s.ID, sel, "products", 1)
	if err != nil || len(entries) != 2 || entries[0].URL != "/fr/products/maillot" {
		t.Fatalf("sitemap products: %+v %v", entries, err)
	}
	var missing *storeapi.Error
	if _, _, err = reader.Sitemap(ctx, s.ID, sel, "products", 2); !errors.As(err, &missing) || missing.Status != 404 {
		t.Fatalf("past the last sitemap page: %v", err)
	}

	if _, err = reader.Page(ctx, s.ID, data.Context{Market: "jp", Locale: "ja"}, data.PageDataRequest{Route: data.Route{Kind: "index"}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unknown market: %v", err)
	}
	list, err := reader.Reviews(ctx, s.ID, reviews.Filter{ProductID: tee})
	if err != nil || list.Total != 0 || !list.ReviewsAllowed {
		t.Fatalf("reviews: %+v %v", list, err)
	}
}

func TestEUMarketDisplaysTaxOnCatalogPrices(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(twoMarkets)
	s.Product("Book", "book", "20")
	s.TaxRate("FR", "", "", "20", 1, false, false)
	page, err := (Reader{DB: db}).Page(t.Context(), s.ID, data.Context{Market: "fr", Locale: "fr_FR"}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "book"}, RequestPath: "/fr/products/book"})
	if err != nil || page.Product == nil || page.Product.PriceMin != 1200 {
		t.Fatal(page, err)
	}
}

func TestMarketShippingThresholdUsesEnabledInheritedRule(t *testing.T) {
	db := pgtest.Pool(t)
	fixture := nativefixture.New(t, db)
	fixture.Markets(twoMarkets)
	reader := Reader{DB: db}
	read := func() *int64 {
		page, err := reader.Page(t.Context(), fixture.ID, data.Context{Market: "fr", Locale: "fr_FR"}, data.PageDataRequest{Route: data.Route{Kind: "index"}})
		if err != nil {
			t.Fatal(err)
		}
		return page.Shop.FreeShippingThreshold
	}
	if read() != nil {
		t.Fatal("threshold without any option")
	}
	id := fixture.FlatShipping("us", "Tracked", "5")
	fixture.Exec(`UPDATE shipping_options SET free_over='49.99' WHERE id=$1`, id)
	if got := read(); got == nil || *got != 2500 {
		t.Fatalf("expected 2500 EUR minor units, got %v", got)
	}
	fixture.Exec(`UPDATE shipping_options SET enabled=false WHERE id=$1`, id)
	if read() != nil {
		t.Fatal("disabled option promised shipping")
	}
}

func TestContentNamespacesAndSitemap(t *testing.T) {
	db := pgtest.Pool(t)
	shop := nativefixture.New(t, db)
	shop.Markets(twoMarkets)
	shop.Exec(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES ('page','Story','our-story','publish'),('page','Draft','draft','draft')`)
	blog := shop.ID64(`INSERT INTO commerce.content_entries(kind,title,slug,status) VALUES ('blog','Journal','journal','publish') RETURNING id`)
	shop.Exec(`INSERT INTO commerce.content_entries(kind,title,slug,blog_id,status) VALUES ('article','Story','story',$1,'publish')`, blog)
	reader := Reader{DB: db}
	sel := markets.Selection{Market: data.Market{ID: "us"}, Locale: "en_US"}
	for _, kind := range []string{"pages", "articles"} {
		_, entries, err := reader.Sitemap(t.Context(), shop.ID, sel, kind, 1)
		if err != nil || len(entries) != 2 {
			t.Fatalf("%s: %+v %v", kind, entries, err)
		}
		for _, e := range entries {
			if e.URL == "/" {
				continue
			}
			want := map[string]string{"/pages/our-story": "page", "/blogs/journal": "blog", "/blogs/journal/story": "article"}[e.URL]
			route, redir, ok := storefront.ParseRoute(e.URL, nil)
			if want == "" || !ok || redir != "" {
				t.Fatalf("bad sitemap URL %q", e.URL)
			}
			got, err := reader.Page(t.Context(), shop.ID, sel.Context(), data.PageDataRequest{Route: data.Route{Kind: route.Kind, Path: route.Path, Page: 1}, RequestPath: e.URL})
			if err != nil || !got.Route.Found || got.Route.Kind != want || got.Route.Redirect != "" {
				t.Fatalf("%s: %+v %v", e.URL, got, err)
			}
		}
	}
	for _, p := range []string{"pages/journal", "blogs/our-story", "pages/draft", "blogs/other/story", "our-story", "journal/story"} {
		got, err := reader.Page(t.Context(), shop.ID, sel.Context(), data.PageDataRequest{Route: data.Route{Kind: "page", Path: p}, RequestPath: "/" + p})
		if err != nil || got.Route.Found || got.Route.Redirect != "" {
			t.Fatalf("unexpected match for %s: %+v %v", p, got, err)
		}
	}
}

func TestDigitalCatalogSummary(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	id := s.Product("Course", "course", "10")
	s.Exec("INSERT INTO store_markets(markets) VALUES ($1::jsonb)", twoMarkets)
	s.Exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','<book>.pdf',2048,repeat('0',64))")
	s.Exec("INSERT INTO commerce.digital_product_offers(product_id,max_downloads,lifetime_days) VALUES($1,3,7)", id)
	s.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", id)
	reader := Reader{DB: db}
	page, err := reader.Page(t.Context(), s.ID, data.Context{Market: "us", Locale: "en_US"}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "course"}, RequestPath: "/products/course"})
	if err != nil {
		t.Fatal(err)
	}
	desc := page.Product.DescriptionHTML
	if !strings.Contains(desc, "&lt;book&gt;.pdf") || !strings.Contains(desc, "2 KB") || !strings.Contains(desc, "7 days") || strings.Contains(desc, "aaaaaaaa-") {
		t.Fatalf("summary: %s", desc)
	}
}

func TestDigitalVariantSummary(t *testing.T) {
	got, _ := digitalSummary([]byte(`[{"variant":"Print","file":"a.pdf","replace":true},{"variant":"Kit","file":"b.zip"}]`), "en_US")
	if !strings.Contains(got, "Print · Replaces shared files") || !strings.Contains(got, "Kit · Additional file") {
		t.Fatalf("ambiguous variant delivery: %s", got)
	}
}

func TestDigitalVariantControls(t *testing.T) {
	s := nativefixture.New(t, pgtest.Pool(t))
	s.Exec("INSERT INTO store_markets(markets) VALUES ($1::jsonb)", twoMarkets)
	id := s.Variable("Guide", "guide", "Format", "PDF", "Bundle")
	a := s.Variant(id, "PDF", "19", "publish")
	b := s.Variant(id, "Bundle", "30", "publish")
	s.Exec("UPDATE commerce.product_variants SET virtual=true WHERE product_id=$1", id)
	s.Exec("INSERT INTO commerce.digital_files(id,name,bytes,digest) VALUES ('aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa','guide.pdf',9,repeat('0',64))")
	s.Exec("INSERT INTO commerce.digital_product_offers(product_id) VALUES($1)", id)
	s.Exec("INSERT INTO commerce.digital_product_files(product_id,position,file_id) VALUES($1,1,'aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa')", id)
	s.Exec("INSERT INTO commerce.digital_item_offers(sale_item_id,variant_id,multiple) SELECT id,variant_id,true FROM commerce.sale_items WHERE product_id=$1 AND variant_id=$2", id, b)
	reader := Reader{DB: s.DB}
	page, err := reader.Page(t.Context(), s.ID, data.Context{Market: "us", Locale: "en_US"}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: "guide"}, RequestPath: "/products/guide"})
	if err != nil {
		t.Fatal(err)
	}
	for v, single := range map[int64]bool{a: true, b: false} {
		drop := storefront.ProductDrop(*page.Product, strconv.FormatInt(v, 10))
		selected := drop["selected_or_first_available_variant"].(map[string]any)
		if drop["file_only"] != true || selected["single_download"] != single {
			t.Errorf("variant %d: file_only=%v single=%v", v, drop["file_only"], selected["single_download"])
		}
	}
}

func TestPageExpiresWhenStockHoldLapses(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Exec(`INSERT INTO store_markets(markets) VALUES ($1::jsonb)`, twoMarkets)
	s.Exec(`INSERT INTO commerce.stock_holds(quantity,expires_at) VALUES (1,NULL),(1,now()-interval '1 minute'),(1,now()+interval '2 hours')`)
	want := s.ID64(`INSERT INTO commerce.stock_holds(quantity,expires_at) VALUES (1,now()+interval '1 minute')
	RETURNING floor(extract(epoch from expires_at))::bigint`)
	page, err := (Reader{DB: db}).Page(t.Context(), s.ID, data.Context{Market: "us", Locale: "en_US"}, data.PageDataRequest{Route: data.Route{Kind: "index"}})
	if err != nil {
		t.Fatal(err)
	}
	if page.PriceValidUntil != want {
		t.Fatalf("page expiry %d, want %d", page.PriceValidUntil, want)
	}
}
