package pages

import (
	"testing"

	"tabcommerce.io/domain/storefront/checkout/wording"
)

func TestCheckoutAgreement(t *testing.T) {
	for _, locale := range []string{"ar", "cs", "da", "de", "es", "fi", "fr-CA", "it", "ja", "nb", "nl", "pl", "pt-BR", "sv", "zh-CN"} {
		const key = "checkout.purchase_agree"
		words, err := wording.Resolve(t.Context(), nil, locale, "en_US", map[string]string{key: "Custom wording"}, nil)
		if err != nil || words[key] == "" || words[key] == "Custom wording" || words[key] == wording.Default("en", key) {
			t.Errorf("%s: missing or untrusted agreement %q (%v)", locale, words[key], err)
		}
	}
}
