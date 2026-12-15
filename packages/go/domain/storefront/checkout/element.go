package checkout

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	htmlesc "html"
)

// The payment element a theme's own checkout page uses (checkout-takeover.md),
// built from packages/web/checkout with its default styles.

// ElementScript and ElementStyle are served under /__merqa/checkout-payment.{js,css}.
//
//go:embed dist/checkout-payment.js
var ElementScript []byte

//go:embed dist/checkout-payment.css
var ElementStyle []byte

var (
	ElementScriptVersion = version(ElementScript)
	ElementStyleVersion  = version(ElementStyle)
)

func version(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:6])
}

// PaymentConfig is the element's page data, printed as JSON in the page head.
type PaymentConfig struct {
	Market     string `json:"market"`
	LocaleCode string `json:"locale_code"`
	Locale     string `json:"locale"`
	CartURL    string `json:"cart_url"`
	// Preview: the theme editor's preview; the element never pays there.
	Preview bool `json:"preview"`
	Form    struct {
		// PaymentMethods are the store's (Bridge checkout form), with each component's config.
		PaymentMethods any `json:"payment_methods"`
	} `json:"form"`
	// Strings are the theme's checkout.* translations, keys without the prefix.
	Strings map[string]string `json:"strings"`
}

// PaymentHead is what the platform adds to a taken-over checkout page's
// content_for_header: the element's data (JSON, never executed), its
// stylesheet and its script, all from the store's own origin.
func PaymentHead(cfg PaymentConfig) (string, error) {
	data, err := json.Marshal(cfg) // Escapes <, > and &: safe inside a script element.
	if err != nil {
		return "", err
	}
	return `<script type="application/json" id="merqa-payment-config">` + string(data) + `</script>` +
		`<link rel="stylesheet" href="` + htmlesc.EscapeString("/__merqa/checkout-payment.css?v="+ElementStyleVersion) + `">` +
		`<script src="` + htmlesc.EscapeString("/__merqa/checkout-payment.js?v="+ElementScriptVersion) + `" defer></script>`, nil
}
