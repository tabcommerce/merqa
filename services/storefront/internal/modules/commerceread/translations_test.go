package commerceread

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

func TestFieldLevelMarketFallback(t *testing.T) {
	db := pgtest.Pool(t)
	fixture := nativefixture.New(t, db)
	fixture.Exec("INSERT INTO store_markets(markets) VALUES ($1::jsonb)", strings.Replace(twoMarkets, `["fr_FR"]`, `["fr_FR","de_DE"]`, 1))
	for mask := 0; mask < 8; mask++ {
		slug := fmt.Sprintf("item-%d", mask)
		id := fixture.Product("Original", slug, "1.00")
		expected := "Original"
		for i, locale := range []string{"en_US", "fr_FR", "de_DE"} {
			if mask&(1<<i) == 0 {
				continue
			}
			expected = locale
			fixture.Exec(`INSERT INTO commerce.translation_fields VALUES($1,'product',$2,'',$3,'title',$3,repeat('a',64),gen_random_uuid())`, fixture.ID, id, locale)
		}
		fixture.Exec(`INSERT INTO commerce.translation_fields VALUES($1,'product',$2,'','en_US','description','<p>Primary</p>',repeat('a',64),gen_random_uuid())`, fixture.ID, id)
		page, err := (Reader{DB: db}).Page(t.Context(), fixture.ID, data.Context{Market: "fr", Locale: "de_DE"}, data.PageDataRequest{Route: data.Route{Kind: "product", Path: slug}})
		if err != nil || page.Product == nil || page.Product.Title != expected || page.Product.DescriptionHTML != "<p>Primary</p>" {
			t.Fatalf("mask %d: %+v %v", mask, page.Product, err)
		}
	}
}

func TestVariantTitlesUseMarketDefault(t *testing.T) {
	db := pgtest.Pool(t)
	fixture := nativefixture.New(t, db)
	fixture.Exec("INSERT INTO store_markets(markets) VALUES ($1::jsonb)", strings.Replace(twoMarkets, `["fr_FR"]`, `["fr_FR","de_DE"]`, 1))
	parent := fixture.Variable("Mug", "mug", "Size", "S", "L")
	id := fixture.Variant(parent, "S", "8.00", "publish")
	fixture.Exec(`INSERT INTO commerce.translation_fields VALUES($1,'product_variant',$2,'','fr_FR','title','Petit',repeat('a',64),gen_random_uuid())`, fixture.ID, id)
	product := data.Product{Type: "variable", Variants: []data.Variant{{ID: strconv.FormatInt(id, 10), Title: "S"}}}
	items := []data.Product{product}
	reader := Reader{DB: db}
	err := reader.read(t.Context(), fixture.ID, data.Context{Market: "fr", Locale: "de_DE"}, func(s *snapshot) error { return s.translateVariantTitles(items) })
	if err != nil || items[0].Variants[0].Title != "Petit" {
		t.Fatalf("variant %+v: %v", items, err)
	}
}
