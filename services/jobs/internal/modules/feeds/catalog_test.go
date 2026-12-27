package feeds

import (
	"encoding/xml"
	"io"
	"slices"
	"strings"
	"testing"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

func TestPublishedFeedUsesOriginalMarketTranslationAndClaim(t *testing.T) {
	// N-2: a new store's Admin has not opened catalogs yet, so it has no catalog settings row. Its feed
	// builds all the same, with no catalogs.
	for _, settings := range []bool{true, false} {
		t.Run(map[bool]string{true: "catalog settings", false: "no catalog settings row"}[settings], func(t *testing.T) {
			publishedFeed(t, settings)
		})
	}
}

func publishedFeed(t *testing.T, catalogSettings bool) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE stores SET password_enabled=false`)
	exec(`INSERT INTO domains(host,kind,is_primary) VALUES ($1, 'platform', true)`, store.String()+".example")
	exec(`INSERT INTO store_runtime(revision,directory) VALUES (1, '{"markets":[{"id":"ca","primary":true,"currency":"CAD","paths":[{"locale":"fr_CA","prefix":""}]}]}') ON CONFLICT(singleton) DO UPDATE SET directory=excluded.directory`)
	exec(`INSERT INTO store_markets(markets) VALUES ('[{"id":"ca","currency":"CAD","currency_decimals":2,"rate":"1","rounding":"none","active":true,"primary":true}]') ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`)
	if catalogSettings {
		exec(`INSERT INTO commerce.catalog_settings DEFAULT VALUES`)
	}
	exec(`INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token) VALUES ('google', 'ca', 'fr_CA', sha256(uuid_send(gen_random_uuid())), 'x')`)
	exec(`INSERT INTO feed_id_rules(destination,base,plugin,evidence) VALUES ('google', 'sku', 'merchant', 'merchant')`)
	exec(`INSERT INTO commerce.store_settings(id,currency,price_decimals) VALUES (1, 'CAD', 2)`)
	exec(`INSERT INTO commerce.media_files(id,url,mime_type) VALUES (9, 'https://media.example/cup.jpg', 'image/jpeg')`)
	for n, status := range []string{"draft", "active"} {
		exec(`INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,sku,regular_price,sale_price,stock_status) VALUES ($1, 'Cup', $2, CASE WHEN $3::text='draft' THEN 'variable' ELSE 'simple' END, $3, true, 'CUP', 20, 15, 'instock')`, n+1, status, status)
	}
	exec(`INSERT INTO commerce.product_media VALUES(1,9,1),(2,9,1)`)
	exec(`INSERT INTO commerce.product_variants(id,product_id,title,sku,regular_price,status) VALUES (3, 1, 'Private', 'PRIVATE', 12, 'private')`)
	rows, err := sqlc.New(db).FeedCatalogPage(ctx, 2)
	if err != nil || len(rows) != 0 {
		t.Fatalf("private variant entered the catalog page: %v, %v", rows, err)
	}
	exec(`INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,public_read) VALUES
	 ('product','custom','color','Finish','single_line_text_field',false,true),
	 ('product','custom','size','Capacity','single_line_text_field',false,true)`)
	exec(`INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
	 VALUES ($1,'product',2,'{"custom":{"color":"Blue","size":"250 ml"}}')`, store)
	exec(`INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision) SELECT $1, 'product', 2, 'ca', locale, field, value, repeat('1',64), gen_random_uuid() FROM (VALUES('','title','Generic'),('fr_CA','title','Tasse'),('fr_CA','slug','tasse')) x(locale,field,value)`, store)
	s := Service{DB: db, Queries: sqlc.New(db), StagingDir: t.TempDir(), Objects: assetstore.NewDirectoryThemeObjects(t.TempDir()), MultiMarket: true}
	if err := s.GenerateStore(ctx, store, nil); err != nil {
		t.Fatal(err)
	}
	links, err := s.Queries.ListFeedCopies(ctx)
	if err != nil || len(links) != 1 {
		t.Fatalf("links %v %v", links, err)
	}
	body, _, err := s.Objects.OpenFeed(ctx, links[0].ObjectID, links[0].FileHash)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"<g:id>CUP</g:id>", "<g:color>Blue</g:color>", "<g:size>250 ml</g:size>", "<g:title>Tasse</g:title>", "/products/tasse", "https://media.example/cup.jpg", "<g:price>20.00 CAD</g:price>", "<g:sale_price>15.00 CAD</g:sale_price>"} {
		if !strings.Contains(string(raw), value) {
			t.Fatalf("missing %s: %s", value, raw)
		}
	}
	if strings.Count(string(raw), "<item>") != 1 {
		t.Fatalf("unpublished product included: %s", raw)
	}
}

// R2-1: store init named the currency and no decimal places, and the feed stopped on the missing
// value ("incomplete published feed catalog"). The feed reads the shop's money as every other reader
// does: a missing value is the default, and what init now writes is used as written.
func TestFeedBuildsWhateverMoneyTheSettingsRowNames(t *testing.T) {
	for name, c := range map[string]struct{ settings, currency, price string }{
		"init wrote currency and places": {`INSERT INTO commerce.store_settings(currency,price_decimals) VALUES ('EUR', 2)`, "EUR", "20.00 EUR"},
		"zero-decimal currency":          {`INSERT INTO commerce.store_settings(currency,price_decimals) VALUES ('JPY', 0)`, "JPY", "20 JPY"},
		"currency without places":        {`INSERT INTO commerce.store_settings(currency) VALUES ('EUR')`, "EUR", "20.00 EUR"},
		"row without money":              {`INSERT INTO commerce.store_settings(base_country) VALUES ('US')`, "USD", "20.00 USD"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db := pgtest.Pool(t)
			store := pgtest.Store(t, db)
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := db.Exec(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			decimals := strings.Count(strings.TrimSuffix(c.price, " "+c.currency), "0") - 1
			exec(`UPDATE stores SET password_enabled=false`)
			exec(`INSERT INTO domains(host,kind,is_primary) VALUES ($1, 'platform', true)`, store.String()+".example")
			exec(`INSERT INTO store_runtime(revision,directory) VALUES (1, jsonb_build_object('markets',jsonb_build_array(jsonb_build_object('id','home','primary',true,'currency',$1::text,'paths','[{"locale":"en_US","prefix":""}]'::jsonb)))) ON CONFLICT(singleton) DO UPDATE SET directory=excluded.directory`, c.currency)
			exec(`INSERT INTO store_markets(markets) VALUES (jsonb_build_array(jsonb_build_object('id','home','currency',$1::text,'currency_decimals',$2::int,'rate','1','rounding','none','active',true,'primary',true))) ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets`, c.currency, decimals)
			exec(`INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token) VALUES ('google', 'home', 'en_US', sha256(uuid_send(gen_random_uuid())), 'x')`)
			exec(`INSERT INTO feed_id_rules(destination,base,plugin,evidence) VALUES ('google', 'sku', 'merchant', 'merchant')`)
			exec(c.settings)
			// The Admin API stores no stock status for a product whose stock is not tracked.
			exec(`INSERT INTO commerce.products(title,slug,product_kind,status,online_store,sku,regular_price) VALUES ('Cup', 'cup', 'simple', 'active', true, 'CUP', 20)`)
			exec(`WITH p AS (INSERT INTO commerce.products(title,slug,product_kind,status,online_store,sku,regular_price) VALUES ('Hat','hat','variable','active',true,'HAT',50) RETURNING id) INSERT INTO commerce.product_variants(product_id,title,sku,status) SELECT id,'No price','UNPRICED','publish' FROM p`)
			s := Service{DB: db, Queries: sqlc.New(db), StagingDir: t.TempDir(), Objects: assetstore.NewDirectoryThemeObjects(t.TempDir()), MultiMarket: true}
			if err := s.GenerateStore(ctx, store, nil); err != nil {
				t.Fatal(err)
			}
			links, err := s.Queries.ListFeedCopies(ctx)
			if err != nil || len(links) != 1 {
				t.Fatalf("links %v %v", links, err)
			}
			body, _, err := s.Objects.OpenFeed(ctx, links[0].ObjectID, links[0].FileHash)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			raw, err := io.ReadAll(body)
			if err != nil {
				t.Fatal(err)
			}
			if want := "<g:price>" + c.price + "</g:price>"; strings.Count(string(raw), "<item>") != 1 || !strings.Contains(string(raw), want) || !strings.Contains(string(raw), "<g:availability>in stock</g:availability>") {
				t.Fatalf("want one in-stock item priced %s: %s", want, raw)
			}
		})
	}
}

func TestFeedAttributesAsJobsRole(t *testing.T) {
	ctx := t.Context()
	owner := pgtest.Pool(t)
	store := pgtest.Store(t, owner)
	_, err := owner.Exec(ctx, `
 UPDATE stores SET password_enabled=false;
 INSERT INTO domains(host,kind,is_primary) VALUES ('shop.example','platform',true);
 INSERT INTO store_runtime(revision,directory) VALUES (1,'{"markets":[{"id":"ca","primary":true,"currency":"CAD","paths":[{"locale":"fr_CA","prefix":""},{"locale":"de_DE","prefix":"/de"}]}]}') ON CONFLICT(singleton) DO UPDATE SET directory=excluded.directory;
 INSERT INTO store_markets(markets) VALUES ('[{"id":"ca","currency":"CAD","currency_decimals":2,"rate":"1","rounding":"none","active":true,"primary":true}]') ON CONFLICT(singleton) DO UPDATE SET markets=excluded.markets;
 INSERT INTO commerce.store_settings(currency) VALUES ('CAD');
 INSERT INTO product_feed_links(destination,market_id,language,token_hash,sealed_token)
 SELECT dest,'ca',lang,sha256(uuid_send(gen_random_uuid())),'x' FROM (VALUES ('google','fr_CA'),('meta','de_DE')) d(dest,lang);

 INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,regular_price) VALUES
 (1,'Chair','chair','variable','active',true,20),
 (2,'Hat','hat','variable','active',true,12),
 (3,'Bag','bag','simple','active',true,10),
 (4,'Shirt','shirt','simple','active',true,15),
 (5,'Cup','cup','simple','active',true,5);
 INSERT INTO commerce.product_variants(id,product_id,title,regular_price) VALUES
 (11,1,'Chair - Black',20),(12,1,'Chair - Blue',20),(21,2,'Hat - S',12),(22,2,'Hat - M',12);
 INSERT INTO commerce.product_options(id,product_id,name,position) VALUES (1,1,'Color',1),(2,1,'Size',2),(3,2,' Größe ',1);
 INSERT INTO commerce.product_option_values(id,option_id,name,position) VALUES
 (1,1,'Black',1),(2,1,'Blue',2),(3,2,'Large',1),(4,3,'S',1),(5,3,'M',2);
 INSERT INTO commerce.variant_option_values(variant_id,option_id,option_value_id) VALUES
 (11,1,1),(11,2,3),(12,1,2),(12,2,3),(21,3,4),(22,3,5);

 INSERT INTO commerce.native_field_definitions(id,owner_type,namespace,key,name,value_type,is_list,public_read,position) VALUES
 (101,'product','custom','color','Finish','single_line_text_field',false,true,1),
 (102,'variant','custom','shade',' Couleur ','single_line_text_field',false,true,1),
 (103,'product','custom','palette','颜色','single_line_text_field',true,true,2),
 (104,'product','custom','size','Size','single_line_text_field',true,true,3),
 (105,'product','secret','color','Color','single_line_text_field',false,false,NULL),
 (106,'product','custom','dimensions','Material','single_line_text_field',false,true,4);
 WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{products.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product','app_demo','size','Size','single_line_text_field',false,id FROM app;
 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 SELECT store_id,kind,id,doc::jsonb FROM store_identity CROSS JOIN (VALUES
 ('product',1,'{"custom":{"color":"Oak"}}'),
 ('variant',11,'{"custom":{"shade":"Ash"}}'),
 ('product',2,'{"custom":{"color":"Green"}}'),
 ('variant',22,'{"custom":{"shade":"Red"}}'),
 ('product',3,'{"custom":{"color":{},"palette":[null,2,{},"Black"," ",false,"White"],"size":["S","M"]}}'),
 ('product',4,'{"custom":{"color":"#FFFFFF","size":["—"],"dimensions":"wrong"},"secret":{"color":"hidden"},"app_demo":{"size":"hidden"}}'),
 ('product',5,'{"custom":{"color":"—","size":["Small"]}}')
 ) x(kind,id,doc);
 -- The product and its selected option value deliberately share id 1.
 INSERT INTO commerce.translation_fields(source_id,object_type,object_id,market_id,locale,field,value,source_digest,revision)
 SELECT store_id,kind,id,market,lang,field,val,repeat('1',64),gen_random_uuid() FROM store_identity CROSS JOIN (VALUES
 ('product',1,'ca','fr_CA','title','Chaise'),
 ('product_option_value',1,'ca','','name','Onyx'),
 ('product_option_value',1,'','fr_CA','name','Locale'),
 ('product_option_value',1,'ca','fr_CA','name','Noir'),
 ('product_option_value',2,'ca','de_DE','name','Blau'),
 ('metafield_value',commerce.translation_child_id(102,'Red'),'ca','fr_CA','label','Rouge'),
 ('metafield_value',commerce.translation_child_id(104,'Small'),'','fr_CA','label','Petit'),
 ('metafield_value',commerce.translation_child_id(104,'Small'),'ca','de_DE','label','Klein'),
 ('metafield_value',commerce.translation_child_id(103,'Black'),'ca','de_DE','label','Schwarz'),
 ('metafield_value',commerce.translation_child_id(103,'White'),'ca','de_DE','label','Weiß')
 ) x(kind,id,market,lang,field,val);`)
	if err != nil {
		t.Fatal(err)
	}
	jobs := roletest.Committed(t, owner, "../../../../../db/roles/jobs.sql", "merqa_jobs_feed_")
	s := Service{DB: jobs, Queries: sqlc.New(jobs), StagingDir: t.TempDir(), Objects: assetstore.NewDirectoryThemeObjects(t.TempDir()), MultiMarket: true}
	if err := s.GenerateStore(ctx, store, nil); err != nil {
		t.Fatal(err)
	}
	links, err := s.Queries.ListFeedCopies(ctx)
	if err != nil || len(links) != 2 {
		t.Fatalf("links %v %v", links, err)
	}
	type offer struct {
		ID    string `xml:"id"`
		Group string `xml:"item_group_id"`
		Title string `xml:"title"`
		Color string `xml:"color"`
		Size  string `xml:"size"`
	}
	wantByLanguage := map[string][]offer{
		"fr_CA": {
			{"11", "1", "Chaise - Black", "Noir", "Large"},
			{"12", "1", "Chaise - Blue", "Blue", "Large"},
			{"21", "2", "Hat - S", "Green", "S"},
			{"22", "2", "Hat - M", "Rouge", "M"},
			{"3", "", "Bag", "Black/White", ""},
			{"4", "", "Shirt", "", ""},
			{"5", "", "Cup", "", "Petit"},
		},
		"de_DE": {
			{"11", "1", "Chair - Black", "Onyx", "Large"},
			{"12", "1", "Chair - Blue", "Blau", "Large"},
			{"21", "2", "Hat - S", "Green", "S"},
			{"22", "2", "Hat - M", "Red", "M"},
			{"3", "", "Bag", "Schwarz/Weiß", ""},
			{"4", "", "Shirt", "", ""},
			{"5", "", "Cup", "", "Klein"},
		},
	}
	for _, link := range links {
		want := wantByLanguage[link.Language]
		body, _, err := s.Objects.OpenFeed(ctx, link.ObjectID, link.FileHash)
		if err != nil {
			t.Fatal(err)
		}
		defer body.Close()
		var rss struct {
			Items []offer `xml:"channel>item"`
		}
		if err := xml.NewDecoder(body).Decode(&rss); err != nil {
			t.Fatal(err)
		}
		if len(rss.Items) != len(want) {
			t.Fatalf("got %+v", rss.Items)
		}
		for _, expected := range want {
			if !slices.Contains(rss.Items, expected) {
				t.Errorf("missing %+v in %+v", expected, rss.Items)
			}
		}
	}
}

func TestFeedAttributesLocalizedNamesAndLists(t *testing.T) {
	for _, names := range [][2]string{{" FARBE ", "Größe"}, {"Couleur", "Taille"}, {"颜色", "尺码"}} {
		p := feedProduct{Options: []feedOption{
			{Name: "Colorway", Value: "Not a color"},
			{Name: "Dimensions", Value: "Not a size"},
			{Name: names[0], Value: "Blue &amp;   Green"},
			{Name: names[1], Value: "Extra&nbsp;Large"},
			{Name: "Color", Value: "Late"},
		}}
		if got := p.attribute("color", feedColor, nil, feedTranslations{}); got != "Blue & Green" {
			t.Errorf("%s: %q", names[0], got)
		}
		if got := p.attribute("size", feedSize, nil, feedTranslations{}); got != "Extra Large" {
			t.Errorf("%s: %q", names[1], got)
		}
	}
	if got := feedColor("Black", "black/White", "#FFF", "Red", "Yellow"); got != "Black/White/Red" {
		t.Errorf("list color: %q", got)
	}
	if got := feedSize(" M ", "M"); got != "M" {
		t.Errorf("list size: %q", got)
	}
}
