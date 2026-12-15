package commerceread

import (
	"reflect"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestAdminMenuPathOnProductAndCollectionPages(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	product := s.Product("Tee", "tee", "20.00")
	collection := s.ID64("INSERT INTO commerce.collections(title,slug,mode,storefront_visible) VALUES ('Summer','summer','manual',true) RETURNING id")
	s.Exec("INSERT INTO commerce.collection_products(collection_id,product_id,position,manual) VALUES ($1,$2,1,true)", collection, product)
	s.Exec("INSERT INTO store_markets(markets) VALUES ($1::jsonb)", twoMarkets)
	s.Exec(`INSERT INTO commerce.translation_fields(source_id, object_type, object_id, market_id, locale, field, value, source_digest, revision)
 VALUES ($1,'merqa_collection',$2,'','fr_FR','slug','ete',repeat('a',64),gen_random_uuid())`, s.ID, collection)
	s.Exec(`INSERT INTO commerce.menus(handle,title,items) VALUES ('main-menu','Main',jsonb_build_array(
 jsonb_build_object('key','season','kind','custom','title','Seasonal picks','url','/collections/all'),
 jsonb_build_object('key','editor','parent_key','season','kind','custom','title','Editor','url','/search'),
 jsonb_build_object('key','leaf','parent_key','editor','kind','collection','title','Featured','url','/collections/summer','resource_id',$1::bigint),
 jsonb_build_object('key','repeat','kind','collection','title','Also featured','resource_id',$1::bigint)))`, collection)
	reader := Reader{DB: db}
	for _, route := range []data.Route{{Kind: "product", Path: "tee"}, {Kind: "collection", Path: "ete"}} {
		t.Run(route.Kind, func(t *testing.T) {
			page, err := reader.Page(t.Context(), s.ID, data.Context{Market: "fr", Locale: "fr_FR"}, data.PageDataRequest{Route: route, Refs: []data.Ref{{Kind: "menu", ID: "main-menu"}}})
			if err != nil {
				t.Fatal(err)
			}
			var target string
			if route.Kind == "collection" {
				target = page.Collection.URL
			} else {
				target = page.Product.Collections[0].URL
			}
			if target != "/fr/collections/ete" {
				t.Fatalf("collection URL = %q", target)
			}
			leaf := data.MenuItem{Title: "Featured", URL: target, Items: []data.MenuItem{}}
			editor := data.MenuItem{Title: "Editor", URL: "/fr/search", Items: []data.MenuItem{leaf}}
			want := []data.MenuItem{
				{Title: "Seasonal picks", URL: "/fr/collections/all", Items: []data.MenuItem{editor}},
				{Title: "Also featured", URL: target, Items: []data.MenuItem{}},
			}
			if got := page.Resources.Menus[0].Items; !reflect.DeepEqual(got, want) {
				t.Fatalf("menu = %+v, want %+v", got, want)
			}
		})
	}
}
