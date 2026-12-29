package storefront

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"strings"

	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/domain/storefront/checkout/wording"
	"tabcommerce.io/domain/storefront/runtime"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto/settings"
)

// The checkout page is the platform's trusted shell (architecture §7.3):
// this template, checkout.css and checkout-model.js + checkout.js. No theme
// layout, script or content_for_header runs on it.
var (
	checkoutScript        = checkout.Script
	checkoutStyle         = checkout.Style
	checkoutScriptVersion = contentVersion(checkoutScript)
	checkoutStyleVersion  = contentVersion(checkoutStyle)
	checkoutTemplate      = checkout.Template
)

// StripeReturnCleanup removes provider query fields before any storefront
// page or source proxy can receive a Stripe return.
func (h *Handler) StripeReturnCleanup(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Preview redirects run after authentication, through previewWriter.
		if _, preview := h.previewToken(r); !preview && (r.Method == http.MethodGet || r.Method == http.MethodHead) && cleanStripeReturn(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// cleanStripeReturn removes the provider result before serving checkout, including
// a merchant theme. Payment still uses the cart session or order key to read state.
func cleanStripeReturn(w http.ResponseWriter, r *http.Request) bool {
	query := r.URL.Query()
	// Hosted adapters return to the exact verified root checkout. No provider
	// query field is an authority for the subsequent authenticated POST.
	hosted := r.URL.Path == "/checkout" && (query.Get("payment_return") == "mollie" || query.Get("payment_return") == "paypal" || query.Get("payment_cancel") == "paypal")
	if !hosted && query.Get("merqa_stripe_return") != "1" {
		return false
	}
	checkoutPath := r.URL.Path
	if path.Clean(checkoutPath) != checkoutPath ||
		(!strings.HasSuffix(checkoutPath, "/checkout") && !strings.HasSuffix(checkoutPath, "/checkouts/pay")) {
		return false
	}
	clean := url.Values{}
	for _, key := range []string{"locale", "market"} {
		if value := query.Get(key); value != "" {
			clean.Set(key, value)
		}
	}
	if key := query.Get("key"); key != "" && strings.HasSuffix(checkoutPath, "/checkouts/pay") {
		clean.Set("key", key)
	}
	location := (&url.URL{Path: checkoutPath, RawQuery: clean.Encode()}).String()
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex")
	http.Redirect(w, r, location, http.StatusSeeOther)
	return true
}

// paymentComponents are the payment components checkout.js hosts (the page
// side of the provider strategy), with the origins each needs. A component
// adds its origins to the page CSP only when a payment method on the page
// uses it.
var paymentComponents = map[string]struct{ script, frame, connect []string }{
	"test":   {}, // Local simulation: no external scripts, frames or requests.
	"paypal": {}, // Authorization navigates to PayPal; no third-party script or iframe.
	"mollie": {}, // Every method pays on Mollie's hosted checkout (a navigation); no script, frame or request.
	"stripe": {
		script:  []string{"https://js.stripe.com", "https://*.js.stripe.com"},
		frame:   []string{"https://js.stripe.com", "https://*.js.stripe.com", "https://hooks.stripe.com"},
		connect: []string{"https://api.stripe.com"},
	},
}

func hostsComponent(component string) bool {
	_, ok := paymentComponents[component]
	return ok
}

// paymentOrigins are the origins of the payment components the form's methods use.
func paymentOrigins(form *storeapi.CheckoutForm) (script, frame, connect []string) {
	seen := map[string]bool{}
	if form == nil {
		return nil, nil, nil
	}
	for _, m := range form.PaymentMethods {
		c, ok := paymentComponents[m.Component]
		if !ok || seen[m.Component] {
			continue
		}
		seen[m.Component] = true
		script, frame, connect = append(script, c.script...), append(frame, c.frame...), append(connect, c.connect...)
	}
	return script, frame, connect
}

func checkoutCSP(form *storeapi.CheckoutForm, nonce string, secure bool, frameAncestors string, tagFrame ...string) string {
	ps, pf, pc := paymentOrigins(form)
	script, frame, connect := append([]string{"'self'"}, ps...), pf, append([]string{"'self'"}, pc...)
	if len(tagFrame) > 0 && tagFrame[0] != "" {
		frame = append(frame, tagFrame[0])
	}
	images := "'self' https: data:"
	fonts := "'self' https: data:"
	if !secure {
		images = "'self' https: http: data:"
		fonts = "'self' https: http: data:"
	}
	policy := fmt.Sprintf("default-src 'none'; script-src %s; style-src 'self' 'nonce-%s'; img-src %s; font-src %s; connect-src %s; ",
		strings.Join(script, " "), nonce, images, fonts, strings.Join(connect, " "))
	if len(frame) > 0 {
		policy += "frame-src " + strings.Join(frame, " ") + "; "
	}
	return policy + "form-action 'self'; base-uri 'none'; frame-ancestors " + frameAncestors
}

// checkoutPreview is the theme editor's preview session the page runs in:
// only that Admin may frame it, and the editor bridge (previewHead) talks to
// that editor for the page.
type checkoutPreview struct {
	AdminOrigin string `json:"adminOrigin"`
	Session     string `json:"session"`
	Sequence    int64  `json:"sequence"`
	// The sample cart's currency: the store's in this market.
	Currency         string `json:"currency"`
	CurrencyDecimals int    `json:"currency_decimals"`
}

func contentVersion(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:6])
}

// checkoutConfig is the page data checkout.js reads from data-config.
type checkoutConfig struct {
	Market     string           `json:"market"`
	LocaleCode string           `json:"locale_code"`
	Locale     string           `json:"locale"`
	Prefix     string           `json:"prefix"`
	HomeURL    string           `json:"home_url"`
	CartURL    string           `json:"cart_url"`
	Preview    *checkoutPreview `json:"preview"`
	// Blocks are the page's content blocks by target (CheckoutLayout.EffectiveBlocks).
	Blocks  map[string][]settings.CheckoutBlock `json:"blocks"`
	Form    *storeapi.CheckoutForm              `json:"form"`
	Strings map[string]string                   `json:"strings"`
	// Pay makes the page the pay page of an existing order.
	Pay *pages.PayPage `json:"pay,omitempty"`
	// Newsletter offers "Email me with news and offers" (the store's native subscription after the
	// order; the preview shows it but never subscribes).
	Newsletter bool `json:"newsletter"`
	// SignedIn hides the Contact section's "Sign in" link (customer-account-pages.md "Session").
	SignedIn   bool   `json:"signed_in,omitempty"`
	RecoveryID string `json:"recovery_id,omitempty"`
	// Receipt makes the page the thank-you page; the order key is in its address.
	Receipt bool `json:"receipt,omitempty"`
}

// writeCheckout renders the checkout page for page; preview is set in the
// theme editor. secure is false only in local development, where the
// merchant's images are served over http.
func writeCheckout(w http.ResponseWriter, page *pages.CheckoutPage, preview *checkoutPreview, secure, proof, metaEnabled bool) error {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	if preview != nil {
		preview.Currency, preview.CurrencyDecimals = page.Currency, page.CurrencyDecimals
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	// The runtime runs on the live checkout only: not in previews, not on pay
	// pages. No third-party analytics origins are added.
	receiptTagURL := ""
	if preview == nil && page.GoogleTagFrameURL != "" && page.ReceiptKey && page.RecoveryID == "" {
		receiptTagURL = "/__merqa/google-tag.js?v=" + contentVersion(receiptTagScript)
	}
	analytics := page.Analytics && preview == nil && page.Pay == nil && !page.ReceiptKey && page.RecoveryID == ""
	config, err := json.Marshal(checkoutConfig{Market: page.Market, LocaleCode: page.LocaleCode, Locale: page.Locale, Prefix: page.Prefix,
		HomeURL: page.Prefix + "/", CartURL: page.Prefix + "/cart", Preview: preview, Blocks: page.Layout.EffectiveBlocks(), Form: page.Form, Strings: page.Strings, Pay: page.Pay, RecoveryID: page.RecoveryID, Receipt: page.ReceiptKey, Newsletter: page.Pay == nil && !page.ReceiptKey && page.RecoveryID == "", SignedIn: page.SignedIn})
	if err != nil {
		return err
	}
	label := func(key string) string {
		if v := page.Strings[key]; v != "" {
			return v
		}
		locale := cmp.Or(page.Locale, page.LocaleCode)
		if name, ok := strings.CutPrefix(key, "receipt_"); ok {
			return wording.Default(locale, "order_received."+name)
		}
		return wording.Default(locale, "checkout."+key)
	}
	var body bytes.Buffer
	title := label("page_title")
	if page.Pay != nil {
		// The order's number; before the email check there is none to show (and never the internal id).
		number := ""
		if page.Pay.Order != nil {
			number = page.Pay.Order.Number
		}
		title = wording.PayTitle(label("pay_title"), number)
	}
	scriptURL := "/__merqa/checkout.js?v=" + checkoutScriptVersion
	loading := label("loading")
	if page.ReceiptKey || page.RecoveryID != "" {
		title = label("receipt_title")
		scriptURL = "/__merqa/receipt.js?v=" + checkout.ReceiptVersion
		loading = label("receipt_loading")
	}
	if page.RecoveryID != "" {
		title = label("recovery_title")
	}
	err = checkoutTemplate.Execute(&body, map[string]any{
		"Cards":         page.Cards,
		"PoliciesLabel": label("policies_label"),
		"PoliciesClose": label("policies_close"),
		"PolicySelect":  label("policy_select"),
		"Policies":      checkoutDocuments(page), "PrivacyNotice": page.PrivacyNotice,
		"ConsentHead": template.HTML(page.ConsentHead), "ConsentWords": page.ConsentWords, "Lang": page.Locale, "Dir": page.Dir, "Title": title + " · " + page.ShopName, "ShopName": page.ShopName,
		"HomeURL": page.Prefix + "/", "CartURL": page.Prefix + "/cart", "Preview": preview != nil, "BrandCSS": page.Brand.CSS(), "Nonce": nonce,
		"Receipt": page.ReceiptKey || page.RecoveryID != "", "Config": string(config), "ScriptURL": scriptURL, "StyleURL": "/__merqa/checkout.css?v=" + checkoutStyleVersion,
		"GoogleTagEnabled": preview == nil && page.GoogleTagFrameURL != "", "ReceiptTagURL": receiptTagURL, "Analytics": analytics, "AnalyticsURL": liveAnalyticsURL(metaEnabled && preview == nil),
		"Proof": proof && preview == nil && !page.ReceiptKey && page.RecoveryID == "",
		"Logo":  page.Logo, "LogoCenter": page.LogoCenter, "LogoRight": page.LogoRight, "CartLabel": label("cart"), "LoadingLabel": loading,
		// The thank-you page loads in its own shape (receipt.js draws the same until the order answers).
		"ReceiptSkeleton": page.ReceiptKey && page.RecoveryID == "", "NoScriptLabel": label("no_script"),
		"PreviewHead": previewHead(preview, map[bool]string{true: "thank-you", false: "checkout"}[page.ReceiptKey]),
	})
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	frameAncestors := "'none'"
	if preview != nil && preview.AdminOrigin != "" {
		frameAncestors = preview.AdminOrigin
	}
	h.Set("Content-Security-Policy", checkoutCSP(page.Form, nonce, secure, frameAncestors, page.GoogleTagFrameURL))
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if page.ReceiptKey || page.RecoveryID != "" {
		h.Set("Referrer-Policy", "no-referrer")
	} else {
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	}
	h.Set("X-Robots-Tag", "noindex")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(body.Bytes())
	return err
}

// previewHead loads the editor bridge into a trusted shell in an editor
// preview, as on theme pages: the shell's selection, refresh and navigation go
// through the bridge's port (protocol 3, architecture §4.4); the shell itself
// listens to no window message. Nothing outside a preview.
func previewHead(preview *checkoutPreview, name string) template.HTML {
	if preview == nil || preview.Session == "" {
		return ""
	}
	return shellBridgeHead(preview.AdminOrigin, preview.Session, preview.Sequence, name)
}

func shellBridgeHead(editorOrigin, session string, sequence int64, name string) template.HTML {
	// EditorBridgeHead escapes the JSON and the script address.
	return template.HTML(runtime.EditorBridgeHead(runtime.EditorBridgeConfig{
		EditorOrigin: editorOrigin, Session: session, Sequence: sequence, Template: name,
	}, "/__merqa/preview.js"))
}

// takeoverCSP is the policy of a theme's own checkout page
// (checkout-takeover.md): scripts only from the store, its theme assets, the
// payment components on the page and the theme's declared external origins
// — the page's script inventory; no inline script runs. Styles, images and
// fonts load as on any theme page.
func takeoverCSP(form *storeapi.CheckoutForm, external []string, assetsOrigin string, secure bool, frameAncestors string) string {
	ps, pf, pc := paymentOrigins(form)
	script := []string{"'self'"}
	if assetsOrigin != "" {
		script = append(script, assetsOrigin)
	}
	script = append(append(script, ps...), external...)
	connect := append(append([]string{"'self'"}, pc...), external...)
	frame := append(append([]string{"'self'"}, pf...), external...)
	open := "https:"
	if !secure {
		open = "https: http:"
	}
	return "default-src 'self'; script-src " + strings.Join(script, " ") + "; style-src 'self' 'unsafe-inline' " + open +
		"; img-src 'self' data: blob: " + open + "; font-src 'self' data: " + open + "; media-src 'self' " + open +
		"; connect-src " + strings.Join(connect, " ") + "; frame-src " + strings.Join(frame, " ") +
		"; form-action 'self'; base-uri 'none'; object-src 'none'; frame-ancestors " + frameAncestors
}

// writeCheckoutTakeover serves the theme's own checkout page (pages rendered it).
func writeCheckoutTakeover(w http.ResponseWriter, page *pages.CheckoutPage, preview *checkoutPreview, secure bool, assetsOrigin string) error {
	frameAncestors := "'none'"
	if preview != nil {
		frameAncestors = preview.AdminOrigin
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", takeoverCSP(page.Form, page.Layout.ExternalOrigins, assetsOrigin, secure, frameAncestors))
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if page.ReceiptKey || page.RecoveryID != "" {
		h.Set("Referrer-Policy", "no-referrer")
	} else {
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	}
	h.Set("X-Robots-Tag", "noindex")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(page.Takeover)
	return err
}

// checkoutKind selects the published theme override, or the platform page.
func checkoutKind(page *pages.CheckoutPage) string {
	if page.Takeover != nil {
		return "takeover"
	}
	return "platform"
}

func (h *Handler) checkout(w http.ResponseWriter, r *http.Request, page *pages.CheckoutPage, preview *checkoutPreview, metaEnabled bool) {
	if page.PolicyRequest {
		writeCheckoutPolicy(w, r, page)
		return
	}
	var err error
	if checkoutKind(page) == "takeover" {
		err = writeCheckoutTakeover(w, page, preview, h.deps.Secure, h.deps.AssetsOrigin)
	} else {
		err = writeCheckout(w, page, preview, h.deps.Secure, h.deps.DirectProof, metaEnabled)
	}
	if err != nil {
		h.fail(w, r, err)
	}
}

func (h *Handler) checkoutJS(w http.ResponseWriter, r *http.Request) {
	serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", checkoutScript, checkoutScriptVersion)
}

func (h *Handler) checkoutCSS(w http.ResponseWriter, r *http.Request) {
	serveCheckoutAsset(w, r, "text/css; charset=utf-8", checkoutStyle, checkoutStyleVersion)
}

// The payment element a theme's own checkout page loads (checkout-takeover.md).
func (h *Handler) checkoutPaymentJS(w http.ResponseWriter, r *http.Request) {
	serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", checkout.ElementScript, checkout.ElementScriptVersion)
}

func (h *Handler) checkoutPaymentCSS(w http.ResponseWriter, r *http.Request) {
	serveCheckoutAsset(w, r, "text/css; charset=utf-8", checkout.ElementStyle, checkout.ElementStyleVersion)
}

// Assets are cached for good under their content hash; any other URL
// revalidates, so an old page never pairs with a newer script by accident.
func serveCheckoutAsset(w http.ResponseWriter, r *http.Request, contentType string, body []byte, version string) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Get("v") == version {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	_, _ = w.Write(body)
}
