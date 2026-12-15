package storefront

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	policy "tabcommerce.io/domain/storefront"
	"tabcommerce.io/storefront/internal/modules/sessions"
)

const funnelWithdrawal = "merqa_funnel_withdraw"

var clickToken = regexp.MustCompile(`^[A-Za-z0-9_-]{1,500}$`)

const funnelWithdrawPath = "/__merqa/consent-withdraw"

func uniqueCookie(r *http.Request, name string) string {
	c := r.CookiesNamed(name)
	if len(c) != 1 {
		return ""
	}
	return c[0].Value
}
func (h *Handler) funnelBootstrap(w http.ResponseWriter, r *http.Request) {
	// An ordinary script fetch has no Origin; require same-origin fetch metadata
	// and a same-origin page referrer. Navigation, prefetch and opaque frames fail closed.
	q := r.URL.Query()
	if r.Method == "GET" && q.Get("view") == "1" && r.Header.Get("Sec-Fetch-Site") == "same-origin" && r.Header.Get("Sec-Fetch-Dest") == "script" && r.Header.Get("Sec-Purpose") == "" && h.deps.Sessions != nil {
		if _, preview := h.previewToken(r); !preview {
			site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
			if err == nil && site.Redirect == "" {
				if permission := h.funnelPermission(r, site.StoreID); permission.Marketing {
					h.observePage(w, r, site.StoreID, permission.Expires)
				}
			}
		}
	}
	h.serveConsentScript(w, r)
}
func (h *Handler) observePage(w http.ResponseWriter, r *http.Request, store uuid.UUID, expires int64) {
	source, err := url.Parse(r.Referer())
	if err != nil || source.Scheme+"://"+source.Host != h.origin(r) {
		return
	}
	fbp := uniqueCookie(r, "_fbp")
	fresh := fbp == ""
	if fresh {
		var buf [4]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return
		}
		fbp = "fb.1." + strconv.FormatInt(time.Now().UnixMilli(), 10) + "." + strconv.FormatUint(uint64(binary.BigEndian.Uint32(buf[:])), 10)
	}
	fbc := uniqueCookie(r, "_fbc")
	click := source.Query().Get("fbclid")
	newClick := clickToken.MatchString(click) && !strings.HasSuffix(fbc, "."+click)
	if newClick {
		fbc = "fb.1." + strconv.FormatInt(time.Now().UnixMilli(), 10) + "." + click
	}
	accepted := h.observeFunnel(w, r, store, sessions.FunnelInput{Name: "PageView"}, fbp, fbc, expires)
	q := r.URL.Query()
	if item := q.Get("item"); item != "" {
		in := sessions.FunnelInput{Name: "ViewContent", IDs: []string{item}}
		if value, err := strconv.ParseFloat(q.Get("value"), 64); err == nil {
			in.Value = &value
			in.Currency = q.Get("currency")
		}
		accepted = h.observeFunnel(w, r, store, in, fbp, fbc, expires) || accepted
	}
	if accepted {
		h.funnelTicket(w, store, fbp)
		if newClick {
			http.SetCookie(w, &http.Cookie{Name: "_fbc", Value: fbc, MaxAge: 7776000, Path: "/", SameSite: http.SameSiteLaxMode, Secure: h.deps.Secure})
		}
	}
	if fresh && accepted {
		http.SetCookie(w, &http.Cookie{Name: "_fbp", Value: fbp, MaxAge: 7776000, Path: "/", SameSite: http.SameSiteLaxMode, Secure: h.deps.Secure})
	}
}
func (h *Handler) observeFunnel(w http.ResponseWriter, r *http.Request, store uuid.UUID, in sessions.FunnelInput, fbp, fbc string, expires int64) bool {
	shopper := h.deps.CartCookies.Shopper(r)
	b := sessions.Beacon{StoreID: store, Origin: h.origin(r), Self: h.origin(r), ClientIP: shopper.IP, UserAgent: shopper.UserAgent}
	accepted, err := h.deps.Sessions.CollectFunnel(r.Context(), b, in, r.Referer(), fbp, fbc, expires)
	if err != nil {
		if h.deps.Logger != nil {
			h.deps.Logger.WarnContext(r.Context(), "Meta funnel intake unavailable")
		}
		return false
	}
	return accepted
}
func (h *Handler) funnelTicket(w http.ResponseWriter, store uuid.UUID, fbp string) {
	http.SetCookie(w, &http.Cookie{Name: funnelWithdrawal, Value: sessions.WithdrawalKey(store, fbp), Path: funnelWithdrawPath, MaxAge: 86400, Secure: h.deps.Secure, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}
func (h *Handler) cartFunnel(w http.ResponseWriter, r *http.Request, store uuid.UUID, raw []byte, expires int64) {
	if r.Header.Get("Origin") != h.origin(r) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return
	}
	var in sessions.FunnelInput
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || in.Name != "AddToCart" && in.Name != "InitiateCheckout" {
		return
	}
	fbp := uniqueCookie(r, "_fbp")
	if h.observeFunnel(w, r, store, in, fbp, uniqueCookie(r, "_fbc"), expires) {
		h.funnelTicket(w, store, fbp)
	}
}

func (h *Handler) funnelPermission(r *http.Request, store uuid.UUID) policy.Permissions {
	u, err := url.Parse(r.Referer())
	if err != nil || u.User != nil || u.Scheme+"://"+u.Host != h.origin(r) {
		return policy.Permissions{}
	}
	directory, err := h.deps.Sites.MarketDirectory(r.Context(), store)
	if err != nil || directory == nil {
		return policy.Permissions{}
	}
	selection, _, _ := policy.Resolve(directory, u.Path)
	if selection.Market.ID != r.URL.Query().Get("market") {
		return policy.Permissions{}
	}
	return policy.ReadConsent(r, store.String(), selection.ConsentRequired(), h.deps.Secure, time.Now())
}
