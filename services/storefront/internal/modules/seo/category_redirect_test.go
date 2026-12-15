package seo_test

import (
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

const redirectMarkets = `[
 {"id":"us","name":"United States","primary":true,"active":true,"countries":["US"],"currency":"USD","currency_decimals":2,"rate":"1","rounding":"none","languages":["en_US"]},
 {"id":"fr","name":"France","active":true,"countries":["FR"],"currency":"EUR","currency_decimals":2,"rate":"0.5","rounding":"none","languages":["fr_FR"],"parent_id":"us",
  "inheritance":{"currency":"custom","catalogs":"inherit","domain_language":"custom","shipping":"inherit"}}]`

// Import receipts alone do not register a route. Explicit merchant redirects still work.
func TestCategoryReceiptsDoNotCreateRoutes(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(redirectMarkets)
	source := uuid.New()
	collection := s.ID64(`INSERT INTO commerce.collections(title, slug, mode, storefront_visible) VALUES ('Chairs', 'chairs', 'manual', true) RETURNING id`)
	s.Exec(`INSERT INTO commerce.conversion_receipts(source_id, category_id, collection_id, original_path) VALUES
		($1, 10, $2, '/product-category/furniture/chairs')`, source, collection)
	s.Exec(`INSERT INTO commerce.storefront_redirect_versions(source_id, revision, last_id) VALUES ($1, 1, 1)`, source)
	s.Exec(`INSERT INTO commerce.storefront_redirects(source_id, id, source_path, target, kind, resource_id) VALUES ($1, 1, '/product-category/moved', '/collections/chairs', 'manual', 0)`, source)

	reader := commerceread.Reader{DB: db}
	us, fr := data.Context{Market: "us", Locale: "en_US"}, data.Context{Market: "fr", Locale: "fr_FR"}
	for _, c := range []struct {
		market data.Context
		path   string
		want   string
	}{
		{us, "/product-category/furniture/chairs", ""},
		{fr, "/product-category/furniture/chairs", ""},
		{fr, "/product-category/furniture/chairs/page/2", ""},
		{us, "/product-category/moved", "/collections/chairs"},
		{fr, "/product-category/moved", "/fr/collections/chairs"},
	} {
		page, err := reader.Page(ctx, s.ID, c.market, data.PageDataRequest{Route: data.Route{Kind: "missing"}, RequestPath: c.path})
		if err != nil || page.Route.Found || page.Route.Redirect != c.want {
			t.Errorf("%s %s: redirect %q found %v err %v, want %q", c.market.Market, c.path, page.Route.Redirect, page.Route.Found, err, c.want)
		}
	}
}
