package storefront

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/themeproto/settings"
)

type policyDocument struct {
	Type, Title, URL, FetchURL string
	Body                       template.HTML
}

const inlinePolicyBytes = 8 << 10

// Content and translations can contain arbitrary page markup. Only the
// checkout rich text allowlist may cross into the trusted payment shell.
func checkoutDocuments(page *pages.CheckoutPage) []policyDocument {
	docs := make([]policyDocument, 0, len(page.Policies))
	for _, p := range page.Policies {
		body := settings.SanitizeCheckoutPolicyHTML(p.ContentHTML)
		if p.Type != "" && body == "" {
			continue // An untyped item is the separate withdrawal link.
		}
		doc := policyDocument{Type: p.Type, Title: p.Title, URL: p.URL, Body: template.HTML(body)}
		if p.Type != "" && len(body) > inlinePolicyBytes {
			version := sha256.Sum256([]byte(strings.Join([]string{page.Market, page.LocaleCode, page.Locale, p.Type, p.Title, p.URL, body}, "\x00")))
			doc.FetchURL = fmt.Sprintf("%s/checkout?%s=%x", page.Prefix, pages.CheckoutPolicyQuery, version)
			if !page.PolicyRequest {
				doc.Body = ""
			}
		}
		docs = append(docs, doc)
	}
	return docs
}

// A digest is a version, never a way to look up an arbitrary page. Only
// return a match from the shop's freshly resolved published documents.
func writeCheckoutPolicy(w http.ResponseWriter, r *http.Request, page *pages.CheckoutPage) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Robots-Tag", "noindex")
	if r.Method != http.MethodGet {
		h.Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	for _, doc := range checkoutDocuments(page) {
		if doc.FetchURL != "" && doc.FetchURL == page.Prefix+"/checkout?"+r.URL.RawQuery {
			_ = json.NewEncoder(w).Encode(struct {
				HTML string `json:"html"`
			}{string(doc.Body)})
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
}
