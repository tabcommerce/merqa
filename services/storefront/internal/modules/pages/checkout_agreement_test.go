package pages

import "testing"

func TestCheckoutAgreement(t *testing.T) {
	for _, locale := range []string{"ar", "cs", "da", "es", "fi", "fr-CA", "it", "ja", "nb", "nl", "pl", "pt-BR", "sv", "zh-CN"} {
		words := map[string]string{}
		fillCheckoutAgreement(words, locale)
		if words["purchase_agree"] == "" {
			t.Errorf("missing agreement for %s", locale)
		}
	}
	words := map[string]string{"purchase_agree": "Custom wording"}
	fillCheckoutAgreement(words, "fr")
	if words["purchase_agree"] != "Custom wording" {
		t.Fatal("overwrote theme agreement")
	}
}
