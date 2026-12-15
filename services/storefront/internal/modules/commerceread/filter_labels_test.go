package commerceread

import (
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/storefront/internal/testutil/nativefixture"
)

// A German store that adds Chinese to its market labels the built-in filters in the language the shopper
// browses, not the market's first language.
func TestBuiltInFilterLabelsFollowTheRequestedLanguage(t *testing.T) {
	db := pgtest.Pool(t)
	s := nativefixture.New(t, db)
	s.Markets(`[{"id":"de","name":"Germany","primary":true,"active":true,"countries":["DE"],"currency":"EUR","currency_decimals":2,"rate":"1","rounding":"none","languages":["de_DE","zh_CN"]}]`)
	s.Product("Hoodie", "hoodie", "40")
	reader := Reader{DB: db}
	for _, c := range []struct {
		locale string
		want   []string
	}{
		{"de_DE", []string{"Preis", "Verfügbarkeit", "Auf Lager", "Ausverkauft"}},
		{"zh_CN", []string{"价格", "库存状态", "有货", "缺货"}},
	} {
		res, err := reader.Query(t.Context(), s.ID, data.Context{Market: "de", Locale: c.locale}, data.ProductQuery{})
		if err != nil {
			t.Fatalf("%s: %v", c.locale, err)
		}
		if len(res.Facets) < 2 || len(res.Facets[0].Values) != 2 {
			t.Fatalf("%s: facets %+v", c.locale, res.Facets)
		}
		got := []string{res.Facets[1].Label, res.Facets[0].Label, res.Facets[0].Values[0].Label, res.Facets[0].Values[1].Label}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%s: labels %q, want %q", c.locale, got, c.want)
			}
		}
	}
}
