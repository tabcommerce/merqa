package storefront

import (
	"net/http/httptest"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestCheckoutFooterWords(t *testing.T) {
	for _, lang := range strings.Fields("en ar cs da de es fi fr it ja nb nl pl pt sv zh") {
		w := checkoutFooterWords(lang)
		if w.policies == "" || w.close == "" || w.selectLabel == "" || (lang != "en" && w == checkoutFooterWords("en")) {
			t.Errorf("incomplete footer for %s: %+v", lang, w)
		}
	}
	for locale, want := range map[string]string{"": "en", "xx": "en", "en-US": "en", "fr_CA": "fr", "ZH-cn": "zh", "no": "nb", "nn-NO": "nb"} {
		if checkoutFooterWords(locale) != checkoutFooterWords(want) {
			t.Errorf("%s: want %s footer", locale, want)
		}
	}
}

func TestCheckoutFooterLocaleAndOverrides(t *testing.T) {
	page := &pages.CheckoutPage{
		Locale: "zh-CN", Dir: "ltr", ShopName: "Store", Form: &storeapi.CheckoutForm{},
		ConsentHead: `<meta name="merqa-consent" content="required">`,
		Policies:    []data.Policy{{Type: "privacy", Title: "隐私政策", URL: "/privacy", ContentHTML: "<p>商店隐私规则</p><script>untrusted()</script>"}},
	}
	check := func(labels ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		if err := writeCheckout(w, page, nil, true, false, false); err != nil {
			t.Fatal(err)
		}
		_, after, _ := strings.Cut(w.Body.String(), "<footer")
		footer, _, _ := strings.Cut(after, "</dialog>")
		if strings.Contains(footer, "untrusted()") || strings.Contains(footer, "Cookie preferences") {
			t.Error("unexpected script or consent entry in the policy reader")
		}
		for _, label := range labels {
			if !strings.Contains(footer, label) {
				t.Errorf("footer missing %q", label)
			}
		}
	}
	check("条款与政策", "关闭", "政策", "<p>商店隐私规则</p>")
	page.Strings = map[string]string{"policies_label": "商店条款", "policies_close": "收起", "policy_select": "选择政策"}
	check("商店条款", "收起", "选择政策")
}

func TestCheckoutPolicyRichText(t *testing.T) {
	const body = `<p onclick="bad()">See <a href="/returns">returns</a>.</p><a href="javascript:alert(1)">text</a><iframe src="/checkout">frame</iframe>`
	docs := checkoutDocuments([]data.Policy{{Type: "shipping", ContentHTML: body}})
	if got := string(docs[0].Body); got != `<p>See <a target="_blank" rel="noopener noreferrer" href="/returns">returns</a>.</p>text` {
		t.Fatalf("unsafe or broken policy markup: %q", got)
	}
}
