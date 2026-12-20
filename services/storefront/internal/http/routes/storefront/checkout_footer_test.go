package storefront

import (
	"encoding/json"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/checkout/wording"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/storeapi"
)

func TestCheckoutFooterWords(t *testing.T) {
	checkoutFooterWords := func(locale string) [3]string {
		return [3]string{wording.Default(locale, "checkout.policies_label"), wording.Default(locale, "checkout.policies_close"), wording.Default(locale, "checkout.policy_select")}
	}
	for _, lang := range strings.Fields("en ar cs da de es fi fr it ja nb nl pl pt sv zh") {
		w := checkoutFooterWords(lang)
		if w[0] == "" || w[1] == "" || w[2] == "" || (lang != "en" && w == checkoutFooterWords("en")) {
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
	docs := checkoutDocuments(&pages.CheckoutPage{Policies: []data.Policy{{Type: "shipping", ContentHTML: body}}})
	if got := string(docs[0].Body); got != `<p>See <a target="_blank" rel="noopener noreferrer" href="/returns">returns</a>.</p>text` {
		t.Fatalf("unsafe or broken policy markup: %q", got)
	}
}

func TestCheckoutPayTitleVariables(t *testing.T) {
	for _, title := range []string{"Pay {number}", "Pay {{number}}", "Pay {{ number }}"} {
		page := &pages.CheckoutPage{ShopName: "Shop", Pay: &pages.PayPage{Order: &storeapi.ReceivedOrder{Number: "$1"}}, Strings: map[string]string{"pay_title": title}}
		w := httptest.NewRecorder()
		if err := writeCheckout(w, page, nil, true, false, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(w.Body.String(), "<title>Pay $1 · Shop</title>") {
			t.Errorf("missing order number for %q", title)
		}
	}
}

func TestCheckoutPolicyFetchBoundToPublishedVersion(t *testing.T) {
	full := strings.Repeat("conditions ", 900)
	page := pages.CheckoutPage{
		Prefix: "/fr", LocaleCode: "fr_FR", Locale: "fr-FR", Market: "fr",
		Form: &storeapi.CheckoutForm{}, Policies: []data.Policy{
			{Type: "terms", Title: "Conditions", URL: "/fr/pages/terms", ContentHTML: `<p onclick="bad()">` + full + "</p><script>bad()</script>"},
			{Type: "privacy", Title: "Privacy", URL: "/fr/pages/privacy", ContentHTML: "<p>Privacy statement</p>"},
		},
	}
	w := httptest.NewRecorder()
	if err := writeCheckout(w, &page, nil, true, false, false); err != nil {
		t.Fatal(err)
	}
	html := w.Body.String()
	src := regexp.MustCompile(`data-src="(/fr/checkout\?checkout_policy=[0-9a-f]{64})"`).FindStringSubmatch(html)
	if src == nil || strings.Contains(html, full) || strings.Contains(html, "bad()") || !strings.Contains(html, "<p>Privacy statement</p>") || !strings.Contains(html, `href="/fr/pages/terms"`) {
		t.Fatal("expected inline short policy and lazy long policy with a link fallback")
	}
	page.Form = nil
	page.PolicyRequest = true
	read := func(url string, p pages.CheckoutPage, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		new(Handler).checkout(w, httptest.NewRequest("GET", url, nil), &p, nil, false)
		if w.Code != code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("got %d %q, want %d uncached", w.Code, w.Header(), code)
		}
		if code != 200 {
			if w.Body.Len() != 0 {
				t.Fatal("unexpected error response body")
			}
			return
		}
		var response map[string]string
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response) != 1 || response["html"] != "<p>"+full+"</p>" {
			t.Fatal("expected only sanitized HTML in policy response")
		}
	}
	read(src[1], page, 200)
	read(src[1]+"&order=1", page, 404)
	read(src[1]+"0", page, 404)
	for _, change := range []func(*pages.CheckoutPage){
		func(p *pages.CheckoutPage) { p.Market = "ca" },
		func(p *pages.CheckoutPage) { p.LocaleCode = "fr_CA" },
		func(p *pages.CheckoutPage) { p.Policies[0].Title += "!" },
		func(p *pages.CheckoutPage) { p.Policies[0].URL += "-2" },
		func(p *pages.CheckoutPage) { p.Policies[0].Type = "shipping" },
		func(p *pages.CheckoutPage) { p.Policies[0].ContentHTML += "!" },
		func(p *pages.CheckoutPage) { p.Policies = nil },
	} {
		stale := page
		stale.Policies = append([]data.Policy(nil), page.Policies...)
		change(&stale)
		read(src[1], stale, 404)
	}
}
