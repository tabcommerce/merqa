package marketpricing

import (
	"strings"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestCatalogEditorRejectsLegacyPriceTransfers(t *testing.T) {
	store := pgtest.Store(t, pgtest.Pool(t))
	r := nativeRouter(t)
	for _, body := range []string{`{"csv":"SKU,Price\nitem,5"}`, `{"list":{"fields":["published"],"rows":[{"product_id":7,"published":true}]}}`, `{"list":{"fields":["price"],"rows":[{"sku":"ITEM","price":"5"}]}}`} {
		res := do(r, store, "POST", "/api/v1/catalogs/eu/prices/preview", body)
		if res.Code != 503 || !strings.Contains(res.Body.String(), "catalog_use_editor") {
			t.Errorf("%s: %d %s", body, res.Code, res.Body)
		}
	}
}
