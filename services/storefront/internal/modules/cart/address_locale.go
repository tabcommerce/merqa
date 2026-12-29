package cart

import (
	"strings"

	"tabcommerce.io/domain/commerce/postal"
	"tabcommerce.io/storefront/internal/storeapi"
)

func localeFields(country string) map[string]storeapi.LocaleRule {
	p := postal.ForCountry(country)
	rules := map[string]storeapi.LocaleRule{}
	for _, f := range []struct {
		key, token string
		offset     int
	}{
		{"first_name", "N", 0}, {"last_name", "N", 1}, {"company", "O", 0}, {"address_1", "A", 0}, {"address_2", "A", 1}, {"city", "C", 0}, {"state", "S", 0}, {"postcode", "Z", 0},
	} {
		pos := strings.Index(p.Layout, f.token)
		// Recipient and street lines remain available for identity and delivery.
		hidden := pos < 0 && f.token != "N" && f.token != "A"
		index := 10*(pos+2) + f.offset
		required := f.token == "N" || f.key == "address_1" || (f.key != "address_2" && strings.Contains(p.Required, f.token))
		if f.token == "Z" {
			required = !hidden
		}
		r := storeapi.LocaleRule{Index: &index, Required: &required, Hidden: &hidden}
		if f.token == "Z" {
			r.Pattern = p.PostalPattern()
		}
		rules[f.key] = r
	}
	return rules
}
