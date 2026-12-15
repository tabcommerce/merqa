package data

import "testing"

func TestFilterLabel(t *testing.T) {
	for locale, want := range map[string]string{"de_DE": "Preis", "es": "Precio", "fr_FR": "Prix", "zh-CN": "价格", "en_US": "Price", "it_IT": "Price"} {
		if got := FilterLabel(locale, "Price"); got != want {
			t.Errorf("%s: %s", locale, got)
		}
	}
}
