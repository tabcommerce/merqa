package storefront

import (
	"net/http"
	"strings"

	platformhttp "tabcommerce.io/platform/http"

	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
)

// PreviewOrders refuses order placement and payment on theme preview hosts
// (both wildcard and fixed). Previews shop a separate guest cart, and a
// theme's own checkout script runs there too, but no order comes from the
// editor (checkout-takeover.md). Reads and cart changes pass.
func PreviewOrders(previewDomain string) func(http.Handler) http.Handler {
	suffix := "." + strings.ToLower(previewDomain)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, fixed := platformhttp.PreviewFrom(r.Context())
			if (fixed || previewDomain != "") && r.Method == http.MethodPost && cartroutes.OrderCall(r.URL.Path) {
				if token, ok := strings.CutSuffix(requestHost(r), suffix); fixed || ok && token != "" && !strings.Contains(token, ".") {
					w.Header().Set("Referrer-Policy", "no-referrer")
					w.Header().Set("X-Robots-Tag", "noindex, nofollow")
					w.Header().Set("Content-Security-Policy", "worker-src 'none'; frame-ancestors 'none'")
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Cache-Control", "private, no-store")
					w.WriteHeader(http.StatusForbidden)
					_, _ = w.Write([]byte(`{"error":{"code":"preview_read_only","message":"Theme previews never place orders."}}`))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
