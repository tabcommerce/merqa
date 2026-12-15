package storefront

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"tabcommerce.io/domain/platformevents"
	policy "tabcommerce.io/domain/storefront"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/storeapi"
)

// marketingShopper derives the market from the same-origin page and the identity from
// the HttpOnly customer and cart cookies. The browser supplies neither identity nor authorization.
func (h *Handler) marketingShopper(r *http.Request, checkMarket bool) (uuid.UUID, storeapi.MarketingShopper) {
	var unknown storeapi.MarketingShopper
	session, cart := h.deps.CartCookies.AccountSession(r), h.deps.CartCookies.Token(r)
	browser := h.deps.CartCookies.SubscriptionToken(r)
	useBrowser := session == "" && browser != "" && h.deps.BrowserShopper != nil
	if (!useBrowser && ((session == "" && cart == "") || h.deps.MarketingShopper == nil)) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return uuid.Nil, unknown
	}
	if _, preview := h.previewToken(r); preview {
		return uuid.Nil, unknown
	}
	page, err := url.Parse(r.Referer())
	if err != nil || page.Scheme+"://"+page.Host != h.origin(r) {
		return uuid.Nil, unknown
	}
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if err != nil || site.Redirect != "" {
		return uuid.Nil, unknown
	}
	enabled, err := h.deps.Sites.EmailMarketingEnabled(r.Context(), site.StoreID)
	if err != nil || !enabled || lastgood.Marked(r.Context()) {
		return uuid.Nil, unknown
	}
	dir, err := h.deps.Sites.MarketDirectory(r.Context(), site.StoreID)
	if err != nil || dir == nil || lastgood.Marked(r.Context()) {
		return uuid.Nil, unknown
	}
	sel, _, _ := policy.Resolve(dir, page.Path)
	if sel.Market.ID == "" || (checkMarket && r.URL.Query().Get("market") != sel.Market.ID) || !policy.ReadConsent(r, site.StoreID.String(), sel.ConsentRequired(), h.deps.Secure, time.Now()).Marketing {
		return uuid.Nil, unknown
	}
	if useBrowser {
		shopper, err := h.deps.BrowserShopper(r.Context(), site.StoreID, browser)
		if err != nil || !shopper.Known {
			return uuid.Nil, unknown
		}
		return site.StoreID, shopper
	}
	key := subscriberKeyFor(site.StoreID, session, cart)
	shopper := h.subscribers.resolve(r.Context(), key, func(ctx context.Context) (storeapi.MarketingShopper, error) {
		return h.deps.MarketingShopper(ctx, site.StoreID, session, cart)
	})
	if !shopper.Known {
		return uuid.Nil, unknown
	}
	return site.StoreID, shopper
}

func (h *Handler) marketingObservation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	defer w.WriteHeader(http.StatusNoContent)
	if r.Header.Get("Origin") != h.origin(r) {
		return
	}
	var observation struct {
		Topic   string `json:"topic"`
		Product int64  `json:"product"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	dec.DisallowUnknownFields()
	if dec.Decode(&observation) != nil || dec.Decode(new(any)) != io.EOF || !platformevents.VisitorTopic(observation.Topic) || observation.Product <= 0 {
		return
	}
	store, shopper := h.marketingShopper(r, true)
	if shopper.SubscriptionID > 0 {
		_, _ = h.deps.Events.Observe(r.Context(), store, observation.Topic, observation.Product, shopper.SubscriptionID)
	}
}

// InvalidateSubscriberOnChange forgets the incoming credentials after a successful
// newsletter or identity mutation. Store lookup reuses the router's request-local host cache.
func (h *Handler) InvalidateSubscriberOnChange(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/storefront/v1/forms/subscribe", "/api/storefront/v1/forms/subscription", "/api/storefront/v1/checkout", "/api/storefront/v1/account/email", "/api/storefront/v1/account/logout":
			if r.Method != http.MethodPost {
				next.ServeHTTP(w, r)
				return
			}
		case "/api/storefront/v1/checkout/customer":
			if r.Method != http.MethodPut {
				next.ServeHTTP(w, r)
				return
			}
		default:
			next.ServeHTTP(w, r)
			return
		}
		customer, cart := h.deps.CartCookies.AccountSession(r), h.deps.CartCookies.Token(r)
		if customer == "" && cart == "" {
			next.ServeHTTP(w, r)
			return
		}
		out := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(out, r)
		if out.Status() < 200 || out.Status() >= 300 {
			return
		}
		site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
		if err != nil || site.Redirect != "" {
			return
		}
		if customer != "" {
			h.subscribers.forget(subscriberKeyFor(site.StoreID, customer, ""))
		}
		if cart != "" {
			h.subscribers.forget(subscriberKeyFor(site.StoreID, "", cart))
		}
	})
}
