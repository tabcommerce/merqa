package cart

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/sites"
)

// maxPermalinkLines bounds one link; a cart rarely holds more distinct lines.
const maxPermalinkLines = 50

// registerPermalink serves GET /cart/{id}:{quantity}[,…][?discount=CODE&note=TEXT]
// (Shopify cart permalinks): a new cart with those lines, then checkout. A
// local theme preview (merqa theme dev) uses it to hand its cart to the
// store's real checkout. market and locale choose the market as in the API.
func registerPermalink(r chi.Router, svc *cart.Service, logger *slog.Logger, cookies Cookies, edgeCountry bool) {
	r.Get("/cart/{lines:[0-9]+:[0-9]+(?:,[0-9]+:[0-9]+)*}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Robots-Tag", "noindex")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" && r.Header.Get("Sec-Fetch-Mode") != "navigate" {
			http.Error(w, "Cross-origin request denied", http.StatusForbidden)
			return
		}
		lines, ok := parsePermalink(chi.URLParam(r, "lines"))
		query := r.URL.Query()
		coupon := strings.TrimSpace(query.Get("discount"))
		note := strings.TrimSpace(query.Get("note"))
		if !ok || len(query.Get("market")) > 40 || len(query.Get("locale")) > 40 || len(coupon) > 100 || utf8.RuneCountInString(note) > 2000 {
			http.Error(w, "Invalid cart link", http.StatusBadRequest)
			return
		}
		visit := cart.Visit{Host: r.Host, Market: query.Get("market"), Locale: query.Get("locale"), Customer: cookies.AccountSession(r), Shopper: cookies.Shopper(r)}
		token, prefix, err := svc.Permalink(r.Context(), visit, lines, coupon, note)
		switch {
		case errors.Is(err, sites.ErrUnknownHost) || errors.Is(err, sites.ErrPreviewExpired):
			http.NotFound(w, r)
			return
		case errors.Is(err, cart.ErrSignedOut):
			// The customer cookie names an ended session: start over as a guest.
			w.Header().Add("Set-Cookie", cookies.CustomerCookie("", 0, false, time.Now()))
			http.Redirect(w, r, r.URL.RequestURI(), http.StatusSeeOther)
			return
		case errors.Is(err, cart.ErrMarket):
			http.Error(w, "Unknown market or language", http.StatusBadRequest)
			return
		case err != nil:
			logger.WarnContext(r.Context(), "cart permalink unavailable")
			http.Error(w, "Your cart is temporarily unavailable. Please try again.", http.StatusServiceUnavailable)
			return
		}
		if token == "" {
			// Nothing could be added (sold out or unknown): show the cart, unchanged.
			http.Redirect(w, r, prefix+"/cart", http.StatusSeeOther)
			return
		}
		w.Header().Add("Set-Cookie", cookies.Cookie(token))
		http.Redirect(w, r, prefix+"/checkout", http.StatusSeeOther)
	})
}

// parsePermalink reads "id:quantity,…": ids above zero, quantities 1–999,
// at most maxPermalinkLines lines.
func parsePermalink(raw string) ([]cart.Line, bool) {
	parts := strings.Split(raw, ",")
	if len(parts) == 0 || len(parts) > maxPermalinkLines {
		return nil, false
	}
	lines := make([]cart.Line, 0, len(parts))
	for _, part := range parts {
		id, quantity, ok := strings.Cut(part, ":")
		if !ok {
			return nil, false
		}
		n, err1 := strconv.ParseInt(id, 10, 64)
		q, err2 := strconv.Atoi(quantity)
		if err1 != nil || err2 != nil || n < 1 || q < 1 || q > 999 {
			return nil, false
		}
		lines = append(lines, cart.Line{ID: n, Quantity: q})
	}
	return lines, true
}
