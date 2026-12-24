package wording

import (
	"testing"

	"tabcommerce.io/themeproto"
)

func TestResolveCheckoutLanguage(t *testing.T) {
	theme := themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
		"locales/en.default.json": []byte(`{"checkout":{"contact":"Default theme","cart":"Bag"}}`),
		"locales/fr.json":         []byte(`{"checkout":{"contact":"Thème","purchase_agree":"No consent","test_notice":"Not a test"}}`),
	}}
	source := map[string]string{"checkout.contact": "Original", "checkout.cart": "My cart"}
	resolve := func(locale string, edits map[string]string) map[string]string {
		t.Helper()
		got, err := Resolve(t.Context(), theme, locale, "en_US", edits, source)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := resolve("fr_CA", nil); got["checkout.contact"] != "Thème" || got["checkout.test_notice"] == "Not a test" || got["checkout.purchase_agree"] == "No consent" {
		t.Fatal(got["checkout.contact"], got["checkout.test_notice"], got["checkout.purchase_agree"])
	}
	if got := resolve("fr_CA", map[string]string{"checkout.contact": "Nous écrire", "checkout.test_notice": "Invalid"}); got["checkout.contact"] != "Nous écrire" || got["checkout.test_notice"] == "Invalid" {
		t.Fatal("store edits or locked messages")
	}
	if got := resolve("it_IT", nil)["checkout.cart"]; got != "Carrello" {
		t.Fatalf("Italian fell through to %q", got)
	}
	if got := resolve("zz_ZZ", nil)["checkout.contact"]; got != "Original" {
		t.Fatalf("missing source-language fallback: %q", got)
	}
}

func TestReceiptNetPayment(t *testing.T) {
	for lang, messages := range messages().languages {
		if messages["order_received.net_payment"] == "" {
			t.Errorf("missing net payment in %s", lang)
		}
	}
	out := map[string]string{"order_received.net_payment": "Net payment"}
	themeWords(out, map[string]string{"customer.order.net_payment": "Amount after refunds"})
	if out["order_received.net_payment"] != "Amount after refunds" {
		t.Fatal(out)
	}
}

func TestEditableMessages(t *testing.T) {
	for _, key := range []string{"checkout.purchase_agree", "checkout.purchase_consent_many", "checkout.test_notice", "checkout.purchase_test", "checkout.purchase_notice", "checkout.unknown", "customer.login", "checkout.test_mode"} {
		if Editable(key) {
			t.Errorf("editable %s", key)
		}
	}
	if !Editable("checkout.contact") || !Editable("order_received.thank_you_name") {
		t.Fatal("missing editable wording")
	}
	for _, v := range []string{"", " ", "Pay <a>{amount}</a>", "Pay", "Pay {unknown}", "Pay {amount} {amount}", "Pay {{amount}", "Pay {amount} {bad var}"} {
		if Valid("checkout.pay_amount", "Pay {amount}", v) {
			t.Errorf("accepted %q", v)
		}
	}
	if !Valid("checkout.pay_amount", "Pay {amount}", "Pay {{ amount }}") || !Valid("order_received.thank_you_name", "Hello {{ name }}", "Welcome {name}") {
		t.Fatal("valid placeholders rejected")
	}
}

func TestCheckoutCatalogCoverage(t *testing.T) {
	for _, lang := range []string{"en", "ar", "cs", "da", "de", "es", "fi", "fr", "it", "ja", "nb", "nl", "pl", "pt", "sv", "zh"} {
		for key := range messages().languages["en"] {
			text := messages().languages[lang][key]
			if text == "" {
				t.Errorf("%s: missing %s", lang, key)
			}
			if Editable(key) && !Valid(key, text, text) {
				t.Errorf("%s invalid %s: %q", lang, key, text)
			}
		}
	}
}

func TestStoreOverridesSurviveThemeChanges(t *testing.T) {
	for _, label := range []string{"First", "Second"} {
		theme := themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
			"locales/en.default.json": []byte(`{"checkout":{"contact":"English"}}`),
			"locales/zh-CN.json":      []byte(`{"checkout":{"contact":"` + label + `","pay_amount":"No price"}}`),
		}}
		edits := map[string]string{"checkout.contact": "联系邮箱", "checkout.pay_amount": "支付 {amount}"}
		words, err := Resolve(t.Context(), theme, "zh_CN", "zh_CN", edits, nil)
		if err != nil || words["checkout.contact"] != "联系邮箱" || words["checkout.pay_amount"] != "支付 {amount}" {
			t.Fatalf("%s: %+v, %v", label, words["checkout.pay_amount"], err)
		}
		restored, err := Resolve(t.Context(), theme, "zh_CN", "zh_CN", nil, nil)
		if err != nil || restored["checkout.contact"] != label || restored["checkout.pay_amount"] != Default("zh", "checkout.pay_amount") {
			t.Fatalf("restored %q %q, %v", restored["checkout.contact"], restored["checkout.pay_amount"], err)
		}
	}
}
