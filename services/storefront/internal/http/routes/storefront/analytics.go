package storefront

import (
	_ "embed"
	"net/http"
	"net/url"
	"time"

	policy "tabcommerce.io/domain/storefront"
)

// The first-party runtime (packages/contracts/analytics.md) is platform code served
// with the storefront, like checkout.js; pages name it by content hash.
var (
	//go:embed analytics-loader.js
	analyticsLoader string
	//go:embed consent-read.js
	consentReader string
	//go:embed consent.js
	consentScript []byte
	//go:embed consent-controls.js
	consentControls []byte
	//go:embed meta-ids.js
	metaIDs []byte
	//go:embed analytics.js
	firstPartyAnalytics    []byte
	analyticsScript        = []byte(consentReader + analyticsLoader + "\n(function merqaAnalytics(runtimeScript){if(window.MerqaConsent){\n" + string(metaIDs) + string(googleTagScript) + string(firstPartyAnalytics) + "\n}});")
	analyticsScriptVersion = contentVersion(analyticsScript)
	analyticsScriptURL     = "/__merqa/analytics.js?v=" + analyticsScriptVersion
)

func (h *Handler) analyticsJS(w http.ResponseWriter, r *http.Request) {
	serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", analyticsScript, analyticsScriptVersion)
}

func liveAnalyticsURL(metaEnabled bool) string {
	if metaEnabled {
		return analyticsScriptURL + "&meta=1"
	}
	return analyticsScriptURL
}

// This small private resource also carries a header-only GPC preference from
// privacy tools that do not expose navigator.globalPrivacyControl to scripts.
func (h *Handler) serveConsentScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if r.URL.Query().Get("shopper") == "1" {
		_, shopper := h.marketingShopper(r, false)
		w.Header().Set("Content-Type", "application/json")
		if shopper.Known {
			_, _ = w.Write([]byte("true"))
		} else {
			_, _ = w.Write([]byte("false"))
		}
		return
	}
	h.keepConsent(w, r)
	if h.deps.CartCookies.AccountSession(r) != "" || h.deps.CartCookies.Token(r) != "" || h.deps.CartCookies.SubscriptionToken(r) != "" {
		_, _ = w.Write([]byte("window.__merqaEmailSession=true;\n"))
	}
	if r.Header.Get("Sec-GPC") == "1" {
		_, _ = w.Write([]byte("window.__merqaGPC=true;\n"))
	}
	_, _ = w.Write([]byte(consentReader))
	_, _ = w.Write(consentScript)
}

// keepConsent stores the visitor's own choice again from the server, on a private response (every page
// loads the bootstrap; consentKeep answers right after a choice). The value is the one the request
// carried, never anything else: see policy.KeepConsent for the periods. The market is the one the request
// names, else the referring page's; when neither is known, a store with any market that asks is treated
// as asking, so no choice is kept longer than its strictest market allows.
func (h *Handler) keepConsent(w http.ResponseWriter, r *http.Request) {
	if h.deps.Sites == nil || (!hasCookie(r, "__Host-merqa_consent") && !hasCookie(r, "merqa_consent") && !hasCookie(r, "merqa_tracking")) {
		return
	}
	if _, preview := h.previewToken(r); preview {
		return
	}
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if err != nil || site.Redirect != "" {
		return
	}
	dir, err := h.deps.Sites.MarketDirectory(r.Context(), site.StoreID)
	if err != nil || dir == nil {
		return
	}
	required, known := false, false
	if market := r.URL.Query().Get("market"); market != "" {
		if sel, ok := policy.Find(dir, market, ""); ok {
			required, known = sel.ConsentRequired(), true
		}
	} else if u, err := url.Parse(r.Referer()); err == nil && r.Referer() != "" && u.User == nil && u.Scheme+"://"+u.Host == h.origin(r) {
		sel, _, _ := policy.Resolve(dir, u.Path)
		required, known = sel.ConsentRequired(), true
	}
	if !known {
		for _, m := range dir.Markets {
			required = required || (policy.Selection{Market: m}).ConsentRequired()
		}
	}
	for _, c := range policy.KeepConsent(r, site.StoreID.String(), required, h.deps.Secure, time.Now()) {
		http.SetCookie(w, c)
	}
}

func hasCookie(r *http.Request, name string) bool { return len(r.CookiesNamed(name)) > 0 }

// consentKeep answers the browser right after a choice: the record it just wrote comes back as a cookie
// set by the server (storefront-consent.md "How long a choice lasts"). Same-origin only; no body, no state.
func (h *Handler) consentKeep(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Header.Get("Origin") != h.origin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	h.keepConsent(w, r)
	w.WriteHeader(http.StatusNoContent)
}
