package storefront

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/domain/storefront/runtime"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto/settings"
)

func TestCheckoutShell(t *testing.T) {
	hostile := `</script><script>alert(1)</script>`
	form := &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "cod", Title: "Cash " + hostile}}}
	page := &pages.CheckoutPage{ShopName: "Demo " + hostile, Prefix: "/eu", Market: "eu", LocaleCode: "fr_FR", Locale: "fr-FR", Dir: "ltr", Form: form,
		Layout:  settings.CheckoutLayout{Blocks: map[string][]settings.CheckoutBlock{"checkout_information": {{Type: "static_content", Heading: hostile}}}},
		Brand:   pages.Brand{Background: "#fff", Surface: "#eee", Text: "#111", Accent: "#2f4a3a", AccentText: "#fff", HeadingFont: "Georgia, serif", BodyFont: "'Segoe UI', sans-serif", Radius: 6},
		Strings: map[string]string{"submit": "Payer " + hostile}}
	w := httptest.NewRecorder()
	if err := writeCheckout(w, page, nil, true, false, false); err != nil {
		t.Fatal(err)
	}
	body := w.Body.String()
	csp := w.Header().Get("Content-Security-Policy")
	nonce := regexp.MustCompile(`'nonce-([A-Za-z0-9+/=_-]+)'`).FindStringSubmatch(csp)
	if nonce == nil || !strings.Contains(csp, "script-src 'self';") || !strings.Contains(csp, "connect-src 'self';") || !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "http:") {
		t.Fatalf("csp: %q", csp)
	}
	for name, want := range map[string]string{"Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff", "X-Robots-Tag": "noindex", "Content-Type": "text/html; charset=utf-8"} {
		if w.Header().Get(name) != want {
			t.Errorf("%s = %q", name, w.Header().Get(name))
		}
	}
	// Exactly one script (ours, content-hashed), one style element carrying the nonce, no inline handlers.
	scripts := regexp.MustCompile(`<script[^>]*>`).FindAllString(body, -1)
	if len(scripts) != 1 || !strings.Contains(scripts[0], `src="/__merqa/checkout.js?v=`+checkoutScriptVersion+`"`) {
		t.Fatalf("scripts: %v", scripts)
	}
	styles := regexp.MustCompile(`<style[^>]*>`).FindAllString(body, -1)
	if len(styles) != 1 || !strings.Contains(styles[0], `nonce="`+nonce[1]+`"`) || !strings.Contains(body, `href="/__merqa/checkout.css?v=`+checkoutStyleVersion+`"`) {
		t.Fatalf("styles: %v", styles)
	}
	if strings.Contains(body, "alert(1)</script>") || regexp.MustCompile(`\son[a-z]+=`).MatchString(body) || strings.Contains(body, "content_for_header") {
		t.Fatalf("hostile text reached the page as markup:\n%s", body)
	}
	if strings.Contains(body, "ZgotmplZ") || !strings.Contains(body, `--merqa-font-body:'Segoe UI', sans-serif`) || !strings.Contains(body, `--merqa-font-heading:Georgia, serif`) {
		t.Fatalf("brand fonts must reach the page as CSS:\n%s", body)
	}
	if !strings.Contains(body, `--merqa-accent:#2f4a3a`) || !strings.Contains(body, `lang="fr-FR"`) || !strings.Contains(body, `href="/eu/cart"`) || !strings.Contains(body, `href="/eu/"`) {
		t.Fatalf("brand, language or links missing:\n%s", body)
	}
	// The page data travels as one escaped attribute and decodes to the contract shapes.
	raw := regexp.MustCompile(`data-config="([^"]*)"`).FindStringSubmatch(body)
	var config struct {
		Market     string                              `json:"market"`
		LocaleCode string                              `json:"locale_code"`
		Locale     string                              `json:"locale"`
		Prefix     string                              `json:"prefix"`
		CartURL    string                              `json:"cart_url"`
		HomeURL    string                              `json:"home_url"`
		Preview    bool                                `json:"preview"`
		Blocks     map[string][]settings.CheckoutBlock `json:"blocks"`
		Form       storeapi.CheckoutForm               `json:"form"`
		Strings    map[string]string                   `json:"strings"`
	}
	if raw == nil || json.Unmarshal([]byte(html.UnescapeString(raw[1])), &config) != nil || len(config.Blocks["checkout_information"]) != 1 || config.Blocks["checkout_information"][0].Heading != hostile || config.Form.PaymentMethods[0].Title != "Cash "+hostile ||
		config.Market != "eu" || config.LocaleCode != "fr_FR" || config.CartURL != "/eu/cart" || config.Strings["submit"] != "Payer "+hostile {
		t.Fatalf("config: %+v", config)
	}
	// Brand values that are not plain CSS never reach the style element.
	evil := *page
	evil.Brand = pages.Brand{Accent: "red;}</style><script>alert(1)</script>", BodyFont: "x;}body{display:none", Radius: 99}
	w = httptest.NewRecorder()
	_ = writeCheckout(w, &evil, nil, true, false, false)
	style := regexp.MustCompile(`(?s)<style[^>]*>(.*?)</style>`).FindStringSubmatch(w.Body.String())
	if style == nil || strings.ContainsAny(style[1], "<>") || strings.Contains(style[1], "display:none") || !strings.Contains(style[1], "--merqa-accent:#1a1a1a") || !strings.Contains(style[1], "--merqa-radius:8px") {
		t.Fatalf("hostile brand reached the style element: %v", style)
	}
	// Local development serves http images from the merchant's own origin.
	w = httptest.NewRecorder()
	_ = writeCheckout(w, page, nil, false, false, false)
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "img-src 'self' https: http: data:") {
		t.Fatalf("insecure csp: %q", w.Header().Get("Content-Security-Policy"))
	}

	// Assets are content-hashed and cached for good only under their current hash.
	h := &Handler{}
	for path, want := range map[string]string{
		"/__merqa/checkout.js?v=" + checkoutScriptVersion: "public, max-age=31536000, immutable",
		"/__merqa/checkout.js?v=old":                      "no-cache",
		"/__merqa/checkout.css?v=" + checkoutStyleVersion: "public, max-age=31536000, immutable",
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		if strings.HasPrefix(path, "/__merqa/checkout.js") {
			h.checkoutJS(w, r)
		} else {
			h.checkoutCSS(w, r)
		}
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != want || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}

}

func TestCheckoutPaymentCSP(t *testing.T) {
	csp := func(methods ...storeapi.PaymentMethod) string {
		page := &pages.CheckoutPage{ShopName: "Demo", Locale: "en-US", Dir: "ltr", Form: &storeapi.CheckoutForm{PaymentMethods: methods},
			Layout: settings.CheckoutLayout{}, Strings: map[string]string{}}
		w := httptest.NewRecorder()
		if err := writeCheckout(w, page, nil, true, false, false); err != nil {
			t.Fatal(err)
		}
		// Each response has its own nonce; compare the policies without it.
		return regexp.MustCompile(`'nonce-[^']+'`).ReplaceAllString(w.Header().Get("Content-Security-Policy"), "'nonce'")
	}
	plain := csp(storeapi.PaymentMethod{ID: "cod"})
	stripe := csp(storeapi.PaymentMethod{ID: "cod"}, storeapi.PaymentMethod{ID: "merqa_stripe", HasFields: true, Component: "stripe", Config: map[string]any{"publishable_key": "pk_test_x"}})
	unknown := csp(storeapi.PaymentMethod{ID: "merqa_x", HasFields: true, Component: "evil.example"})
	if strings.Contains(plain, "stripe") || strings.Contains(unknown, "stripe") || strings.Contains(unknown, "evil") || plain != unknown {
		t.Fatalf("no component, no extra origins:\n%s\n%s", plain, unknown)
	}
	for _, want := range []string{"script-src 'self' https://js.stripe.com https://*.js.stripe.com;", "frame-src https://js.stripe.com https://*.js.stripe.com https://hooks.stripe.com;", "connect-src 'self' https://api.stripe.com;"} {
		if !strings.Contains(stripe, want) {
			t.Errorf("stripe CSP lacks %q:\n%s", want, stripe)
		}
	}
	if strings.Contains(plain, "frame-src") {
		t.Fatalf("frames stay closed without a component: %s", plain)
	}
}

func TestPayPalNeedsNoThirdPartyScripts(t *testing.T) {
	form := &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "merqa_paypal", Component: "paypal"}}}
	if !hostsComponent("paypal") {
		t.Fatal("PayPal must use the shared checkout")
	}
	policy := checkoutCSP(form, "response-specific", true, "'none'")
	if policy != checkoutCSP(nil, "response-specific", true, "'none'") {
		t.Fatalf("PayPal redirect needs no extra script or frame permissions: %s", policy)
	}
}

// In the theme editor the checkout page is framed by the Admin only and knows
// its preview session; the live page is never framed and has no session.
func TestCheckoutPreviewIsFramedByAdmin(t *testing.T) {
	page := &pages.CheckoutPage{ShopName: "Demo", Locale: "en-US", Dir: "ltr", Form: &storeapi.CheckoutForm{},
		Layout: settings.CheckoutLayout{}, Strings: map[string]string{},
		Logo: &pages.Logo{Src: "https://shop.test/logo.png", Width: 140, Height: 18}}
	config := func(body string) map[string]any {
		m := regexp.MustCompile(`data-config="([^"]*)"`).FindStringSubmatch(body)
		var out map[string]any
		if m == nil || json.Unmarshal([]byte(html.UnescapeString(m[1])), &out) != nil {
			t.Fatalf("no config in %s", body)
		}
		return out
	}
	w := httptest.NewRecorder()
	if err := writeCheckout(w, page, &checkoutPreview{AdminOrigin: "https://admin.test", Session: "s-1"}, true, false, false); err != nil {
		t.Fatal(err)
	}
	preview, _ := config(w.Body.String())["preview"].(map[string]any)
	if csp := w.Header().Get("Content-Security-Policy"); !strings.HasSuffix(csp, "frame-ancestors https://admin.test") || preview["adminOrigin"] != "https://admin.test" || preview["session"] != "s-1" {
		t.Fatalf("preview csp %q config %v", csp, preview)
	}
	if !strings.Contains(w.Body.String(), `<img class="merqa-co-logo" src="https://shop.test/logo.png" width="140" height="18" alt="Demo">`) {
		t.Fatalf("logo missing: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	page.Logo = nil
	if err := writeCheckout(w, page, nil, true, false, false); err != nil {
		t.Fatal(err)
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.HasSuffix(csp, "frame-ancestors 'none'") || config(w.Body.String())["preview"] != nil || strings.Contains(w.Body.String(), "merqa-co-logo") {
		t.Fatalf("live page: %q", csp)
	}
}

// The first-party runtime uses only the existing same-origin policy; preview/pay pages omit it.
func TestCheckoutCSPAnalytics(t *testing.T) {
	form := &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "cod", Title: "Cash"}}}
	base := pages.CheckoutPage{ShopName: "Demo", Locale: "en", Dir: "ltr", Form: form, Layout: settings.CheckoutLayout{}}
	render := func(page pages.CheckoutPage, preview *checkoutPreview) (string, string) {
		t.Helper()
		w := httptest.NewRecorder()
		if err := writeCheckout(w, &page, preview, true, false, false); err != nil {
			t.Fatal(err)
		}
		return w.Body.String(), w.Header().Get("Content-Security-Policy")
	}
	strip := regexp.MustCompile(`'nonce-[^']+'`)
	_, plain := render(base, nil)

	on := base
	on.Analytics = true
	body, csp := render(on, nil)
	if strings.Contains(csp, "google") || strip.ReplaceAllString(csp, "") != strip.ReplaceAllString(plain, "") {
		t.Fatal("first-party runtime changed CSP")
	}
	if !strings.Contains(body, `<script src="/__merqa/analytics.js?v=`+analyticsScriptVersion+`" defer></script>`) || strings.Contains(body, "merqa-analytics") {
		t.Fatalf("first-party runtime without page data:\n%s", body)
	}
	if strings.Index(body, "/__merqa/analytics.js") > strings.Index(body, "/__merqa/checkout.js") {
		t.Fatal("the runtime must load before checkout.js")
	}

	for name, page := range map[string]pages.CheckoutPage{"off": base, "pay": func() pages.CheckoutPage { p := on; p.Pay = &pages.PayPage{Key: "wc_order_k", State: "pay"}; return p }()} {
		if body, csp := render(page, nil); strings.Contains(body, "analytics") || strip.ReplaceAllString(csp, "") != strip.ReplaceAllString(plain, "") {
			t.Errorf("%s: collection on the page or Google in its policy: %q", name, csp)
		}
	}
	if body, csp := render(on, &checkoutPreview{AdminOrigin: "https://admin.test"}); strings.Contains(body, "analytics.js") || strings.Contains(csp, "google") {
		t.Errorf("preview: collection on the page or Google in its policy: %q", csp)
	}
}

func TestBuiltinTestGatewayCheckout(t *testing.T) {
	form := &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "merqa_test", HasFields: true, Component: "test", Config: map[string]any{"test_mode": true}}}}

	policy := checkoutCSP(form, "nonce", true, "'none'")
	if strings.Contains(policy, "https://") || strings.Contains(policy, "frame-src") {
		t.Fatalf("test gateway must not add external origins: %s", policy)
	}
}

// "Email me with news and offers" is offered on checkout (and shown in the
// editor preview, which never subscribes) but not on an existing order's pay page.
func TestCheckoutNewsletterOptIn(t *testing.T) {
	form := &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "cod", Title: "Cash"}}}
	base := pages.CheckoutPage{ShopName: "Demo", Prefix: "", Market: "us", LocaleCode: "en_US", Locale: "en-US", Dir: "ltr", Form: form}
	pay := base
	pay.Pay = &pages.PayPage{Key: "wc_order_k", State: "pay"}
	for name, c := range map[string]struct {
		page    pages.CheckoutPage
		preview *checkoutPreview
		want    bool
	}{
		"checkout": {base, nil, true},
		"preview":  {base, &checkoutPreview{AdminOrigin: "https://admin.test", Session: "s-1"}, true},
		"pay":      {pay, nil, false},
	} {
		w := httptest.NewRecorder()
		if err := writeCheckout(w, &c.page, c.preview, true, false, false); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(html.UnescapeString(w.Body.String()), `"newsletter":true`); got != c.want {
			t.Errorf("%s: newsletter offered = %v, want %v", name, got, c.want)
		}
	}
}

// A theme that ships templates/checkout renders the checkout; otherwise the
// platform page does, whatever payment methods the store has; the editor
// previews the same page (checkout-takeover.md).
func TestCheckoutKindFollowsTheTheme(t *testing.T) {
	takeover := []byte("<main>theme</main>")
	hosted := &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "cod"}}}
	unhosted := &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "stripe", HasFields: true}}}
	for _, tc := range []struct {
		form     *storeapi.CheckoutForm
		takeover []byte
		want     string
	}{
		{hosted, takeover, "takeover"},
		{hosted, nil, "platform"},
		{unhosted, takeover, "takeover"},
		{unhosted, nil, "platform"},
	} {
		if got := checkoutKind(&pages.CheckoutPage{Form: tc.form, Takeover: tc.takeover}); got != tc.want {
			t.Errorf("methods=%v takeover=%v: %s, want %s", tc.form.PaymentMethods, tc.takeover != nil, got, tc.want)
		}
	}
}

func TestCheckoutTakeoverHeadersAndCSP(t *testing.T) {
	stripe := storeapi.PaymentMethod{ID: "merqa_stripe", HasFields: true, Component: "stripe", Config: map[string]any{"publishable_key": "pk_test_x"}}
	page := &pages.CheckoutPage{Form: &storeapi.CheckoutForm{PaymentMethods: []storeapi.PaymentMethod{{ID: "cod"}, stripe}},
		Layout:   settings.CheckoutLayout{ExternalOrigins: []string{"https://widget.example.com", "https://reviews.example.net:8443"}},
		Takeover: []byte(`<html><head><script src="/__merqa/checkout-payment.js"></script></head><body><merqa-payment></merqa-payment></body></html>`)}
	w := httptest.NewRecorder()
	if err := writeCheckoutTakeover(w, page, nil, true, "https://assets.merqa.test"); err != nil {
		t.Fatal(err)
	}
	h := w.Header()
	if w.Code != 200 || w.Body.String() != string(page.Takeover) || h.Get("Cache-Control") != "private, no-store" || h.Get("X-Robots-Tag") != "noindex" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("headers: %d %v", w.Code, h)
	}
	csp := map[string]string{}
	for _, d := range strings.Split(h.Get("Content-Security-Policy"), ";") {
		if f := strings.Fields(d); len(f) > 0 {
			csp[f[0]] = strings.Join(f[1:], " ")
		}
	}
	want := map[string]string{
		"default-src":     "'self'",
		"script-src":      "'self' https://assets.merqa.test https://js.stripe.com https://*.js.stripe.com https://widget.example.com https://reviews.example.net:8443",
		"connect-src":     "'self' https://api.stripe.com https://widget.example.com https://reviews.example.net:8443",
		"frame-src":       "'self' https://js.stripe.com https://*.js.stripe.com https://hooks.stripe.com https://widget.example.com https://reviews.example.net:8443",
		"style-src":       "'self' 'unsafe-inline' https:",
		"img-src":         "'self' data: blob: https:",
		"font-src":        "'self' data: https:",
		"form-action":     "'self'",
		"base-uri":        "'none'",
		"object-src":      "'none'",
		"frame-ancestors": "'none'",
	}
	for name, value := range want {
		if csp[name] != value {
			t.Errorf("%s = %q, want %q", name, csp[name], value)
		}
	}
	// Inline and eval'd scripts never run on the page that takes the payment.
	if strings.Contains(csp["script-src"], "unsafe") || strings.Contains(csp["script-src"], "nonce") || strings.Contains(csp["script-src"], "https:") && !strings.Contains(csp["script-src"], "https://") {
		t.Fatalf("script-src too open: %s", csp["script-src"])
	}

	// No component and no declared origins: scripts from the store and its theme assets only.
	page.Form.PaymentMethods, page.Layout.ExternalOrigins = []storeapi.PaymentMethod{{ID: "cod"}}, nil
	w = httptest.NewRecorder()
	if err := writeCheckoutTakeover(w, page, &checkoutPreview{AdminOrigin: "https://admin.test"}, false, ""); err != nil {
		t.Fatal(err)
	}
	policy := w.Header().Get("Content-Security-Policy")
	for _, part := range []string{"script-src 'self';", "connect-src 'self';", "frame-src 'self';", "img-src 'self' data: blob: https: http:;", "frame-ancestors https://admin.test"} {
		if !strings.Contains(policy, part) {
			t.Errorf("preview/local policy lacks %q: %s", part, policy)
		}
	}

	// The element's assets are cached for good only under their content version.
	hd := &Handler{}
	for path, want := range map[string]string{
		"/__merqa/checkout-payment.js?v=" + checkout.ElementScriptVersion: "public, max-age=31536000, immutable",
		"/__merqa/checkout-payment.js?v=old":                              "no-cache",
		"/__merqa/checkout-payment.css?v=" + checkout.ElementStyleVersion: "public, max-age=31536000, immutable",
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		if strings.HasPrefix(path, "/__merqa/checkout-payment.js") {
			hd.checkoutPaymentJS(w, r)
		} else {
			hd.checkoutPaymentCSS(w, r)
		}
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != want || w.Body.Len() == 0 {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}

// The thank-you page loads in its own shape and says what it is loading; the
// checkout and cart recovery keep theirs.
func TestReceiptShellLoadsInItsOwnShape(t *testing.T) {
	render := func(page *pages.CheckoutPage) string {
		page.ShopName, page.Locale, page.Dir, page.Form = "Demo", "en", "ltr", &storeapi.CheckoutForm{}
		page.Layout = settings.CheckoutLayout{}
		w := httptest.NewRecorder()
		if err := writeCheckout(w, page, nil, true, false, false); err != nil {
			t.Fatal(err)
		}
		return w.Body.String()
	}
	receipt := render(&pages.CheckoutPage{ReceiptKey: true, Strings: map[string]string{"receipt_loading": "Chargement de votre commande…"}})
	if !strings.Contains(receipt, "merqa-co-ty-skeleton") || !strings.Contains(receipt, "Chargement de votre commande…") || !strings.Contains(receipt, "/__merqa/receipt.js") {
		t.Fatalf("receipt shell: %s", receipt)
	}
	for name, page := range map[string]*pages.CheckoutPage{"checkout": {Strings: map[string]string{}}, "recovery": {RecoveryID: "9", Strings: map[string]string{}}} {
		if body := render(page); strings.Contains(body, "merqa-co-ty-skeleton") {
			t.Errorf("%s drew the receipt skeleton", name)
		}
	}
	// The store's notice and policies load as a shape in the main column, only when the store has them.
	for name, page := range map[string]*pages.CheckoutPage{"receipt": {ReceiptKey: true}, "checkout": {}} {
		page.Strings = map[string]string{}
		page.PrivacyNotice = `Read <a href="/privacy">privacy</a>.<br>Thank you.`
		if body := render(page); strings.Count(body, "merqa-co-sk-footer") != 1 || !strings.Contains(body, string(page.PrivacyNotice)) {
			t.Errorf("%s: footer notice or skeleton missing", name)
		}
		page.PrivacyNotice = ""
		if body := render(page); strings.Contains(body, "merqa-co-sk-footer") {
			t.Errorf("%s: footer skeleton without a footer", name)
		}
	}
}

// The checkout, pay, receipt and recovery pages close with one row of links: the store's policies, then the privacy
// choices. The panel itself stays outside the footer, which moves with every view of the page.
func TestCheckoutFooterEndsItsPolicyRowWithThePrivacyChoices(t *testing.T) {
	const entry = `<li data-merqa-consent-entry></li>`
	const head = `<meta name="merqa-consent" content="required">`
	policies := []data.Policy{{Type: "refund", Title: "Refund policy", URL: "/policies/refund-policy"}, {Type: "shipping", Title: "Shipping policy", URL: "/policies/shipping-policy"},
		{Type: "privacy", Title: "Privacy policy", URL: "/policies/privacy-policy"}, {Type: "terms", Title: "Terms of service", URL: "/policies/terms-of-service"}, {Title: "Withdraw from contract", URL: "/withdrawal"}}
	for name, view := range map[string]pages.CheckoutPage{"checkout": {}, "pay": {Pay: &pages.PayPage{}}, "receipt": {ReceiptKey: true}, "recovery": {RecoveryID: "9"}} {
		render := func(policies []data.Policy, head string) (footer, body string) {
			page := view
			page.ShopName, page.Locale, page.Dir, page.Form, page.Policies, page.ConsentHead = "Demo", "en", "ltr", &storeapi.CheckoutForm{}, policies, head
			w := httptest.NewRecorder()
			if err := writeCheckout(w, &page, nil, true, false, false); err != nil {
				t.Fatal(err)
			}
			_, rest, _ := strings.Cut(w.Body.String(), "<footer")
			footer, _, _ = strings.Cut(rest, "</footer>")
			return footer, w.Body.String()
		}
		footer, body := render(policies, head)
		at := 0
		for _, p := range policies {
			link := `<li><a href="` + p.URL + `" target="_blank" rel="noopener">` + p.Title + `</a></li>`
			if i := strings.Index(footer, link); i < at {
				t.Errorf("%s: %s missing or out of order in %s", name, p.Title, footer)
			} else {
				at = i
			}
		}
		if !strings.Contains(footer, entry+"</ul>") || strings.Contains(footer, "data-merqa-consent-controls") || !strings.Contains(body, "data-merqa-consent-controls") {
			t.Errorf("%s: the choices do not close the row, or the panel moves with it: %s", name, footer)
		}
		// A store without policies or a notice still lets a shopper reach the choices, and the loading page keeps their place.
		if footer, body = render(nil, head); !strings.Contains(footer, entry) || !strings.Contains(body, "merqa-co-sk-footer") {
			t.Errorf("%s: no way to the privacy choices without policies: %s", name, footer)
		}
		if footer, _ = render(policies, ""); strings.Contains(footer, "consent") || !strings.Contains(footer, "Terms of service") {
			t.Errorf("%s: an entry without the consent runtime: %s", name, footer)
		}
		if _, body = render(nil, ""); strings.Contains(body, "<footer") {
			t.Errorf("%s: an empty footer", name)
		}
	}
}

func TestStripeReturnQueryIsRemovedBeforeRendering(t *testing.T) {
	for _, tc := range []struct{ path, query, want string }{
		{"/checkout", "payment_return=paypal&token=foreign&PayerID=untrusted", "/checkout"},
		{"/checkout", "payment_return=mollie&id=foreign", "/checkout"},
		{"/checkout", "payment_cancel=paypal&token=foreign", "/checkout"},
		{"/checkout", "merqa_stripe_return=1&payment_intent=pi_dummy&payment_intent_client_secret=fixture&redirect_status=succeeded", "/checkout"},
		{"/de/checkouts/pay", "merqa_stripe_return=1&key=wc_order_k&locale=de&market=eu&payment_intent_client_secret=fixture&redirect_status=failed&next=//untrusted.example", "/de/checkouts/pay?key=wc_order_k&locale=de&market=eu"},
		{"/checkout", "market=eu", ""},
		{"/products/example", "merqa_stripe_return=1&payment_intent=pi_dummy", ""},
		{"//untrusted.example/checkout", "merqa_stripe_return=1&payment_intent=pi_dummy", ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "https://shop.example"+tc.path+"?"+tc.query, nil)
		w := httptest.NewRecorder()
		if got := cleanStripeReturn(w, r); got != (tc.want != "") || w.Header().Get("Location") != tc.want {
			t.Errorf("%s handled=%v, Location=%q, want %q", tc.path, got, w.Header().Get("Location"), tc.want)
		}
		if tc.want != "" && (w.Code != http.StatusSeeOther || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Referrer-Policy") != "no-referrer") {
			t.Errorf("%s return response = %d %v", tc.path, w.Code, w.Header())
		}
	}
}

// A signed-in shopper is not offered "Sign in" at checkout: the config says signed_in only for a page
// requested with a customer session.
func TestCheckoutConfigSignedIn(t *testing.T) {
	config := func(body string) map[string]any {
		m := regexp.MustCompile(`data-config="([^"]*)"`).FindStringSubmatch(body)
		var out map[string]any
		if m == nil || json.Unmarshal([]byte(html.UnescapeString(m[1])), &out) != nil {
			t.Fatalf("no config in %s", body)
		}
		return out
	}
	for _, signedIn := range []bool{false, true} {
		page := &pages.CheckoutPage{ShopName: "Demo", Locale: "en-US", Dir: "ltr", Form: &storeapi.CheckoutForm{}, SignedIn: signedIn}
		w := httptest.NewRecorder()
		if err := writeCheckout(w, page, nil, true, false, false); err != nil {
			t.Fatal(err)
		}
		if got, _ := config(w.Body.String())["signed_in"].(bool); got != signedIn {
			t.Fatalf("signed_in = %v, want %v", got, signedIn)
		}
	}
}

// In the theme editor the trusted shells speak to the editor the way theme
// pages do: through the shared editor bridge (protocol 3, MessageChannel port),
// configured for the preview session. Live pages never load it.
func TestPreviewShellsLoadTheEditorBridge(t *testing.T) {
	bridgeHead := regexp.MustCompile(`<script type="application/json" id="merqa-preview-config">([^<]*)</script><script src="/__merqa/preview.js"></script>`)
	read := func(t *testing.T, body, csp string) runtime.EditorBridgeConfig {
		t.Helper()
		m := bridgeHead.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("preview shell lacks the editor bridge:\n%s", body)
		}
		var config runtime.EditorBridgeConfig
		if err := json.Unmarshal([]byte(m[1]), &config); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(csp, "script-src 'self'") {
			t.Fatalf("the shell's policy does not allow the same-origin bridge: %q", csp)
		}
		return config
	}
	form := &storeapi.CheckoutForm{}
	for _, tc := range []struct {
		name     string
		page     pages.CheckoutPage
		template string
	}{
		{"checkout", pages.CheckoutPage{ShopName: "Demo", Locale: "en", Dir: "ltr", Form: form}, "checkout"},
		{"thank you", pages.CheckoutPage{ShopName: "Demo", Locale: "en", Dir: "ltr", Form: form, ReceiptKey: true}, "thank-you"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			page := tc.page
			if err := writeCheckout(w, &page, &checkoutPreview{AdminOrigin: "https://admin.test", Session: "s-1", Sequence: 7}, true, false, false); err != nil {
				t.Fatal(err)
			}
			got := read(t, w.Body.String(), w.Header().Get("Content-Security-Policy"))
			if got.EditorOrigin != "https://admin.test" || got.Session != "s-1" || got.Sequence != 7 || got.Template != tc.template {
				t.Fatalf("bridge config %+v", got)
			}
			live := httptest.NewRecorder()
			page = tc.page
			if err := writeCheckout(live, &page, nil, true, false, false); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(live.Body.String(), "merqa-preview-config") || strings.Contains(live.Body.String(), "/__merqa/preview.js") {
				t.Fatal("the live page loads the editor bridge")
			}
		})
	}
	t.Run("account", func(t *testing.T) {
		page := &account.Page{ShopName: "Demo", Locale: "en", Dir: "ltr"}
		w := httptest.NewRecorder()
		if err := writeAccount(w, page, &account.Preview{AdminOrigin: "https://admin.test", Session: "s-2", Sequence: 4}, true, false); err != nil {
			t.Fatal(err)
		}
		got := read(t, w.Body.String(), w.Header().Get("Content-Security-Policy"))
		if got.EditorOrigin != "https://admin.test" || got.Session != "s-2" || got.Sequence != 4 || got.Template != "customers/account" {
			t.Fatalf("bridge config %+v", got)
		}
		live := httptest.NewRecorder()
		if err := writeAccount(live, page, nil, true, false); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(live.Body.String(), "merqa-preview-config") {
			t.Fatal("the live account center loads the editor bridge")
		}
	})
}

func TestCheckoutRendersOnlyMetaEnablement(t *testing.T) {
	page := &pages.CheckoutPage{Analytics: true, Form: &storeapi.CheckoutForm{}}
	for _, preview := range []*checkoutPreview{nil, {}} {
		w := httptest.NewRecorder()
		if err := writeCheckout(w, page, preview, true, false, true); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if strings.Contains(body, "meta=1") != (preview == nil) {
			t.Fatal("unexpected Meta enablement on checkout")
		}
		for _, private := range []string{"pixel_id", "access_token", "test_event_code", "913245678123456", "manifest-secret"} {
			if strings.Contains(body, private) {
				t.Fatal("checkout disclosed private settings")
			}
		}
	}
}
