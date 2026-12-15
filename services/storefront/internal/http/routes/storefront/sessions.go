package storefront

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"

	policy "tabcommerce.io/domain/storefront"

	"tabcommerce.io/storefront/internal/modules/sessions"
	"tabcommerce.io/storefront/internal/modules/sites"
)

// visit is POST /__merqa/v, a first-party session beacon
// (packages/contracts/analytics.md). The answer is always 204 no-store: a
// beacon that breaks a rule is dropped silently. Under the Edge the guard has
// already restored the verified visitor IP as RemoteAddr.
func (h *Handler) visit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	defer w.WriteHeader(http.StatusNoContent)
	if _, ok := h.previewToken(r); ok {
		return
	}
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if err != nil {
		if !errors.Is(err, sites.ErrUnknownHost) {
			h.deps.Logger.WarnContext(r.Context(), "session beacon store lookup failed", "error", err, "host", requestHost(r))
		}
		return
	}
	if r.URL.Query().Has("funnel") {
		if permission := h.funnelPermission(r, site.StoreID); site.Redirect == "" && permission.Marketing {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 8193))
			if err == nil && len(raw) <= 8192 {
				h.cartFunnel(w, r, site.StoreID, raw, permission.Expires)
			}
		}
		return
	}
	if !h.permissions(r, site.StoreID).Analytics {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, sessions.MaxBody+1))
	if err != nil {
		return
	}
	country := ""
	if h.deps.EdgeCountry {
		country = r.Header.Get("X-Merqa-Edge-Country")
	}
	h.deps.Sessions.Collect(sessions.Beacon{
		StoreID: site.StoreID, Origin: r.Header.Get("Origin"), Self: h.origin(r), UserAgent: r.UserAgent(),
		ClientIP: h.deps.CartCookies.Shopper(r).IP, Country: country, Body: body,
	})
}

// Old pages omit the market. In a mixed store we cannot infer the page
// from the beacon path and must use the stricter of its possible modes.
func (h *Handler) permissions(r *http.Request, store uuid.UUID) policy.Permissions {
	dir, err := h.deps.Sites.MarketDirectory(r.Context(), store)
	if err != nil || dir == nil {
		return policy.Permissions{}
	}
	market := r.URL.Query().Get("market")
	sel, ok := policy.Find(dir, market, "")
	if !ok {
		return policy.Permissions{}
	}
	required := sel.ConsentRequired()
	if market == "" {
		for _, m := range dir.Markets {
			if (policy.Selection{Market: m}).ConsentRequired() {
				required = true
				break
			}
		}
	}
	return policy.ReadConsent(r, store.String(), required, h.deps.Secure, time.Now())
}

func (h *Handler) consentCount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, preview := h.previewToken(r); preview || r.Header.Get("Origin") != h.origin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		w.WriteHeader(403)
		return
	}
	q := r.URL.Query()
	event, market := q.Get("event"), q.Get("market")
	if event != "shown" && event != "accepted" && event != "rejected" {
		w.WriteHeader(400)
		return
	}
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if err != nil || site.Redirect != "" {
		w.WriteHeader(404)
		return
	}
	dir, err := h.deps.Sites.MarketDirectory(r.Context(), site.StoreID)
	if err != nil || dir == nil {
		w.WriteHeader(503)
		return
	}
	sel, ok := policy.Find(dir, market, "")
	if !ok {
		w.WriteHeader(400)
		return
	}
	if err := h.deps.Sessions.CountConsentInteraction(r.Context(), site.StoreID, sel.Market.ID, event); errors.Is(err, sessions.ErrConsentBudget) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	} else if err != nil {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// withdrawRecovery takes back the visitor's consent to follow-up on an unfinished
// checkout: the funnel record their browser's withdrawal cookie names is removed.
func (h *Handler) withdrawRecovery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, preview := h.previewToken(r); preview || r.Header.Get("Origin") != h.origin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		w.WriteHeader(403)
		return
	}
	withdraw := uniqueCookie(r, funnelWithdrawal)
	if len(withdraw) == 64 && h.deps.Sessions != nil {
		site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
		if err != nil || site.Redirect != "" {
			w.WriteHeader(404)
			return
		}
		if err = h.deps.Sessions.WithdrawFunnel(r.Context(), site.StoreID, withdraw); err != nil {
			w.WriteHeader(503)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: funnelWithdrawal, Path: funnelWithdrawPath, MaxAge: -1, HttpOnly: true, Secure: h.deps.Secure, SameSite: http.SameSiteStrictMode})
	}
	w.WriteHeader(204)
}
