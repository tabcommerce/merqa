package commerceread

import (
	"fmt"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestSitemapAndAlternatesMatchMarketListings(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	doc := strings.Replace(twoMarkets, `"catalogs":"inherit"`, `"catalogs":"custom"`, 1)
	s.Markets(doc)
	dir, err := markets.BuildDirectory([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	reader := Reader{DB: db}
	s.Product("Always", "always", "10")
	hidden := s.Product("US only", "local", "10")
	empty := s.Variable("Hidden", "hidden", "Size", "S")
	s.Variant(empty, "S", "10", "private")
	shirt := s.Variable("Shirt", "shirt", "Size", "S")
	variant := s.Variant(shirt, "S", "10", "publish")
	s.Exec(`UPDATE commerce.product_variants SET regular_price=NULL WHERE id=$1`, variant)
	s.Exec(`WITH seed AS (INSERT INTO commerce.catalog_settings DEFAULT VALUES RETURNING version) SELECT commerce.replace_catalogs($1::jsonb) FROM seed`, fmt.Sprintf(`[{"id":"fr","currency":"EUR","currency_decimals":2,"selection":"all","market_ids":["fr"],"product_ids":[%d],"excluded_variants":[{"product_id":%d,"variant_ids":[%d]}]}]`, hidden, shirt, variant))
	for _, m := range dir.Markets {
		sel, _ := markets.Find(dir, m.ID, "")
		summary, _, err := reader.Sitemap(t.Context(), s.ID, sel, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		_, entries, err := reader.Sitemap(t.Context(), s.ID, sel, "products", 1)
		if err != nil {
			t.Fatal(err)
		}
		want := 3
		if m.ID == "fr" {
			want = 1
		}
		if summary.Counts["products"] != want || len(entries) != want {
			t.Errorf("%s summary=%d entries=%v want %d", m.ID, summary.Counts["products"], entries, want)
		}
		for _, entry := range entries {
			slug := strings.TrimPrefix(entry.URL, sel.Prefix+"/products/")
			page, err := reader.Page(t.Context(), s.ID, sel.Context(), data.PageDataRequest{Route: data.Route{Kind: "product", Path: slug}})
			if err != nil || page.Product == nil || page.Product.URL != entry.URL {
				t.Errorf("unreachable %s: %v", entry.URL, err)
				continue
			}
			for _, alt := range page.Alternates {
				if slug != "always" && alt.Market == "fr" {
					t.Errorf("unexpected French alternate for %s", slug)
				}
			}
		}
	}
}

func TestSelectedCatalogAppliesBeforeSitemapPagination(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(twoMarkets)
	dir, err := markets.BuildDirectory([]byte(twoMarkets))
	if err != nil {
		t.Fatal(err)
	}
	sel, _ := markets.Find(dir, "fr", "fr_FR")
	reader := Reader{DB: db}
	s.Exec(`INSERT INTO commerce.products(title,slug,status,online_store,product_kind,regular_price)
 SELECT 'Tee','tee-'||n,'active',true,'simple',10 FROM generate_series(1,1002) n ORDER BY n`)
	s.Exec(`INSERT INTO commerce.catalog_settings DEFAULT VALUES; SELECT commerce.replace_catalogs(jsonb_build_array(jsonb_build_object('id','primary','currency','USD','currency_decimals',2,'market_ids',jsonb_build_array('us'),'selection','selected','product_ids',jsonb_agg(id))))
 FROM commerce.products WHERE split_part(slug,'-',2)::int % 2=0`)
	summary, _, err := reader.Sitemap(t.Context(), s.ID, sel, "", 0)
	if err != nil || summary.Counts["products"] != 501 {
		t.Fatalf("summary %+v: %v", summary, err)
	}
	for page, size := range []int{500, 1} {
		_, rows, err := reader.Sitemap(t.Context(), s.ID, sel, "products", page+1)
		if err != nil || len(rows) != size {
			t.Fatalf("page %d length %d: %v", page+1, len(rows), err)
		}
		for i, row := range rows {
			if want := fmt.Sprintf("/fr/products/tee-%d", 2*(page*500+i+1)); row.URL != want {
				t.Fatalf("got %s, want %s", row.URL, want)
			}
		}
	}
}
