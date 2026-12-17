package storefront

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"strings"

	"tabcommerce.io/domain/storefront/account"
)

// The platform account center (customer-account-pages.md): this page,
// account.css and account.js. No theme layout, script or content_for_header
// runs on it; it reads only the same-origin account API.

// accountCSP is the account center's policy: its own script and styles, the
// brand style by nonce, store images and fonts.
func accountCSP(nonce, frameAncestors string, secure, subscriptions bool) string {
	images := "'self' https: data:"
	fonts := "'self' https: data:"
	if !secure {
		images = "'self' https: http: data:"
		fonts = "'self' https: http: data:"
	}
	var script, connect, frame string
	if subscriptions {
		stripe := paymentComponents["stripe"]
		script = " " + strings.Join(stripe.script, " ")
		connect = " " + strings.Join(stripe.connect, " ")
		frame = "frame-src " + strings.Join(stripe.frame, " ") + "; "
	}
	return "default-src 'none'; script-src 'self'" + script + "; style-src 'self' 'nonce-" + nonce + "'; img-src " + images +
		"; font-src " + fonts + "; connect-src 'self'" + connect + "; " + frame + "form-action 'self'; base-uri 'none'; frame-ancestors " + frameAncestors
}

// writeAccount renders the account center for page. editor is set on theme
// editor previews: the app runs on sample data, answers that editor and only
// the Admin may frame it.
func writeAccount(w http.ResponseWriter, page *account.Page, editor *account.Preview, secure, proof bool) error {
	return writeAccountShell(w, page, editor, secure, proof, false)
}

func writeAccountShell(w http.ResponseWriter, page *account.Page, editor *account.Preview, secure, proof, subscriptions bool) error {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	config, err := json.Marshal(page.Config(false, editor))
	if err != nil {
		return err
	}
	var body bytes.Buffer
	fields := map[string]any{
		"ConsentHead": template.HTML(page.ConsentHead), "ConsentWords": page.ConsentWords, "Lang": page.Locale, "Dir": page.Dir, "Title": page.Label("account.title", "My account") + " · " + page.ShopName, "ShopName": page.ShopName,
		"HomeURL": page.Prefix + "/", "CartURL": page.Prefix + "/cart", "Logo": page.Logo, "LogoCenter": page.LogoCenter(), "LogoRight": page.LogoRight(), "Policies": page.Policies,
		"BrandCSS": page.BrandCSS(), "Nonce": nonce, "Config": string(config), "Proof": proof && editor == nil,
		"ScriptURL": "/__merqa/account.js?v=" + account.ScriptVersion, "StyleURL": "/__merqa/account.css?v=" + account.StyleVersion,
		"StoreLabel": page.Label("account.store_nav", "Store"), "ShopLabel": page.Label("account.continue_shopping", "Continue shopping"),
		"CartLabel": page.Label("account.cart", "Cart"), "PoliciesLabel": page.Label("account.policies", "Store policies"),
		"NoScriptLabel": page.Label("account.no_script", "Your account needs JavaScript."),
	}
	if editor != nil {
		// The editor bridge, as on the checkout family (previewHead).
		fields["PreviewHead"] = shellBridgeHead(editor.AdminOrigin, editor.Session, editor.Sequence, "customers/account")
	}
	if err := account.Template.Execute(&body, fields); err != nil {
		return err
	}
	h := w.Header()
	frameAncestors := "'none'"
	if editor != nil {
		frameAncestors = editor.AdminOrigin
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", accountCSP(nonce, frameAncestors, secure, subscriptions && editor == nil))
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Robots-Tag", "noindex")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(body.Bytes())
	return err
}

func (h *Handler) accountJS(w http.ResponseWriter, r *http.Request) {
	serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", account.Script, account.ScriptVersion)
}

func (h *Handler) accountCSS(w http.ResponseWriter, r *http.Request) {
	serveCheckoutAsset(w, r, "text/css; charset=utf-8", account.Style, account.StyleVersion)
}
