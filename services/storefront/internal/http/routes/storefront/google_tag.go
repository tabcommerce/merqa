package storefront

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"tabcommerce.io/domain/merchantfeed"
)

//go:embed google-tag.js
var googleTagScript []byte

//go:embed google-tag-receipt.js
var googleTagReceipt string

// The receipt pages' adapter (/__merqa/google-tag.js): the shared adapter with the purchase
// observer in its slot. The every-page analytics runtime embeds the adapter without it.
const receiptTagSlot = "/* receipt */"

var receiptTagScript = []byte(strings.Replace(string(googleTagScript), receiptTagSlot, googleTagReceipt, 1))

// This response has a separate CSP and an opaque sandbox origin even when directly navigated to.
// No order credentials, parent URL, cookies or DOM references enter the data layer.
const frameBootstrap = `window.dataLayer=[{'gtm.start':Date.now(),event:'gtm.js'}];addEventListener('message',function(e){if(e.source!==parent||!e.data||!['view_item','add_to_cart','begin_checkout','purchase'].includes(e.data.event))return;dataLayer.push({ecommerce:null},e.data)});addEventListener('load',function(e){if(e.target.id==='merqa-container')parent.postMessage('merqa-tag-ready','*')},true);`

func (h *Handler) googleTagFrame(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, preview := h.previewToken(r); preview || r.Header.Get("Sec-Fetch-Dest") != "iframe" {
		http.NotFound(w, r)
		return
	}
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	perms := h.permissions(r, site.StoreID)
	if !perms.Marketing || !perms.Analytics {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	id, err := h.deps.Sites.GoogleTagContainer(r.Context(), site.StoreID)
	if err != nil {
		http.Error(w, "Tag settings unavailable", 503)
		return
	}
	if !merchantfeed.ValidContainer(id) {
		w.WriteHeader(204)
		return
	}
	digest := sha256.Sum256([]byte(frameBootstrap))
	origins := "https://*.googletagmanager.com https://*.google-analytics.com https://*.analytics.google.com https://*.doubleclick.net https://*.googleadservices.com https://www.google.com"
	w.Header().Set("Content-Security-Policy", strings.Join([]string{"sandbox allow-scripts", "default-src 'none'", "script-src 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "' " + origins, "img-src " + origins, "connect-src " + origins, "frame-src " + origins, "frame-ancestors 'self'", "form-action 'none'", "base-uri 'none'"}, "; "))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><script>%s</script><script id="merqa-container" async src="https://www.googletagmanager.com/gtm.js?id=%s"></script>`, frameBootstrap, id)
}
