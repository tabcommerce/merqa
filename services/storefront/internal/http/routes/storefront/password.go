package storefront

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/storefrontaccess"
	"tabcommerce.io/storefront/internal/modules/cachepolicy"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/sites"
)

// accessCookie admits a visitor who entered the storefront password (storefront-password.md). Its
// value is an HMAC of the store with the store's password token, so a new token (any change to the
// password or its switch) ends every admission. The Edge treats requests carrying it as private.
// Behind TLS it is __Host- prefixed and Secure, like the cart cookie; plain HTTP (local) drops both.
const accessCookie = storefrontaccess.SecureCookie

func (h *Handler) accessCookieName() string {
	if h.deps.Secure {
		return accessCookie
	}
	return "merqa_storefront_access"
}

const accessMaxAge = 30 * 24 * 3600

// passwordHome sends an admitted visitor on from /password. A browser carries the address's fragment
// across a redirect that has none of its own, so the empty one keeps a shop link's password
// (storefront-password.md "Shop link") off the store's pages and out of their analytics.
const passwordHome = "/#"

func accessValue(site sites.Site) string {
	return storefrontaccess.Value(site.StoreID, site.Password.Token)
}

func (h *Handler) admitted(r *http.Request, site sites.Site) bool {
	c, err := r.Cookie(h.accessCookieName())
	return err == nil && len(site.Password.Token) > 0 && hmac.Equal([]byte(c.Value), []byte(accessValue(site)))
}

// passwordOpen are the paths a protected store still answers: the platform's static scripts and
// styles, theme assets where this process serves them, health and domain checks. Everything else
// is the store; an /assets path with no asset route would reach the page renderer.
func (h *Handler) passwordOpen(path string) bool {
	switch {
	case path == "/healthz", path == "/healthz/oneclick", path == "/robots.txt", strings.HasPrefix(path, "/.well-known/"):
		return true
	case notifications.OneClickPath(path):
		// One-click unsubscribe (edge.md "One-click unsubscribe"): on every host, before the primary-domain
		// redirect, because RFC 8058 forbids redirecting the POST. Only its exact shape.
		return true
	case strings.HasPrefix(path, "/assets/"):
		return h.deps.Assets != nil && assetPath(path)
	case strings.HasPrefix(path, "/__merqa/"):
		return strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".css")
	}
	return false
}

// assetPath matches the asset route, /assets/{sha}/{name}: two non-empty segments.
func assetPath(path string) bool {
	parts := strings.Split(strings.TrimPrefix(path, "/assets/"), "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] != ""
}

type passwordExitKey struct{}

// Only these withdrawal and unsubscribe requests may continue without a
// storefront password or a published catalog. Their own handlers still check
// the request and its token. In particular, confirming is not unsubscribing.
func passwordExit(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return r.URL.Path == "/reviews/" || r.URL.Path == "/subscriptions/"
	case http.MethodPost:
		switch r.URL.Path {
		case "/api/storefront/v1/forms/withdrawal/review", "/api/storefront/v1/forms/withdrawal/confirm", "/__merqa/challenge/form", "/api/storefront/v1/reviews/unsubscribe":
			return true
		case "/api/storefront/v1/forms/subscription":
			return unsubscribeAction(r)
		}
	}
	return false
}

// PasswordGate stands in front of every storefront route. With the password on, a visitor without
// a valid access cookie gets the password page (or, from a script, 401 password_required), never
// cached; POST /password admits them. Authenticated previews and unknown hosts pass to the routes, which
// answer them as before; a host that redirects to the primary domain redirects every route.
func (h *Handler) PasswordGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, preview := h.previewToken(r)
		if preview {
			h.servePreview(next, w, r, token)
			return
		}
		if r.URL.Path == "/healthz" || r.URL.Path == "/healthz/oneclick" {
			next.ServeHTTP(cachepolicy.Wrap(w, r, preview, h.deps.PurgeBacklog), r)
			return
		}
		site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
		w = cachepolicy.Wrap(w, r, err != nil || site.Password.Enabled, h.deps.PurgeBacklog)
		if h.passwordOpen(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if err == nil && site.ProtectedPlatform() {
			w.Header().Set("X-Robots-Tag", "noindex")
		}
		if errors.Is(err, sites.ErrUnknownHost) {
			if strings.HasPrefix(r.URL.Path, "/media/") {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if err == nil && site.Redirect != "" {
			// The host serves nothing itself: pages and API routes alike go to the primary domain,
			// so no route there answers a protected store without the password.
			h.toPrimary(w, r, site.Redirect)
			return
		}
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if site.Password.Enabled && passwordExit(r) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), passwordExitKey{}, true)))
			return
		}
		if !site.Password.Enabled {
			if r.URL.Path == "/password" {
				http.Redirect(w, r, passwordHome, http.StatusSeeOther)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/password" && r.Method == http.MethodPost {
			h.enter(w, r, site)
			return
		}
		if h.admitted(r, site) {
			if r.URL.Path == "/password" {
				http.Redirect(w, r, passwordHome, http.StatusSeeOther)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if h.protectedWithdrawal(w, r, site) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead || strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"password_required","message":"Enter the store password to continue."}`))
			return
		}
		returnTo := r.URL.RequestURI()
		if r.URL.Path == "/password" {
			returnTo = r.URL.Query().Get("return_to")
		}
		h.passwordPage(w, r, site, pages.PasswordView{Message: site.Password.Message, ReturnTo: localPath(returnTo)})
	})
}

// A merchant re-locking a store must leave its withdrawal function reachable.
func (h *Handler) protectedWithdrawal(w http.ResponseWriter, r *http.Request, site sites.Site) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/withdrawal") || h.deps.Pages == nil || h.deps.Themes == nil {
			return false
		}
		load := h.deps.Themes.Live
		if h.deps.CurrentTheme {
			load = h.deps.Themes.Current
		}
		live, err := load(r.Context(), site.StoreID)
		if err != nil {
			h.fail(w, r, err)
			return true
		}
		result, err := h.deps.Pages.PublicWithdrawalPage(r.Context(), pages.Request{StoreID: site.StoreID, Origin: h.origin(r), Path: r.URL.Path, Query: r.URL.Query(), Theme: live, DirectProof: h.deps.DirectProof})
		if err != nil {
			h.fail(w, r, err)
			return true
		}
		pageHeaders(w.Header(), result)
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.WriteHeader(result.Status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(result.HTML)
		}
		return true
	}
	return false
}

// enter checks the password posted from the store's own password page.
func (h *Handler) enter(w http.ResponseWriter, r *http.Request, site sites.Site) {
	if !sameOrigin(r, h.deps.Secure) {
		http.Error(w, "This form must be sent from the store's own page.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "The form could not be read.", http.StatusBadRequest)
		return
	}
	returnTo := localPath(r.PostForm.Get("return_to"))
	given := strings.TrimSpace(r.PostForm.Get("password"))
	if subtle.ConstantTimeCompare([]byte(given), []byte(site.Password.Value)) != 1 {
		h.passwordPage(w, r, site, pages.PasswordView{Message: site.Password.Message, ReturnTo: returnTo, Error: "That password isn’t right. Try again."})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: h.accessCookieName(), Value: accessValue(site), Path: "/", MaxAge: accessMaxAge, Secure: h.deps.Secure, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}

// localPath keeps a return address on this store; anything else goes home.
func localPath(raw string) string {
	u, err := url.Parse(raw)
	if raw == "" || err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\\r\n") || u.Path == "/password" {
		return "/"
	}
	return raw
}

// passwordPage answers the platform's password page, branded with the store's Brand (or neutral when
// the store's data cannot be read); always private and unindexed.
func (h *Handler) passwordPage(w http.ResponseWriter, r *http.Request, site sites.Site, view pages.PasswordView) {
	if r.URL.Path == "/" || r.URL.Path == "/password" {
		view.VerificationTags, _ = h.deps.Sites.VerificationTags(r.Context(), site.StoreID)
	}
	if h.deps.AdminOrigin != "" {
		view.AdminURL = h.deps.AdminOrigin + "/"
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err == nil {
		view.Nonce = base64.RawURLEncoding.EncodeToString(raw)
	}
	var html []byte
	if h.deps.Pages != nil && h.deps.Themes != nil {
		load := h.deps.Themes.Live
		if h.deps.CurrentTheme {
			load = h.deps.Themes.Current
		}
		if live, err := load(r.Context(), site.StoreID); err == nil {
			html, err = h.deps.Pages.PasswordPage(r.Context(), pages.Request{StoreID: site.StoreID, Origin: h.origin(r), Path: r.URL.Path, Query: url.Values{}, Theme: live}, view)
			if err != nil && h.deps.Logger != nil {
				h.deps.Logger.WarnContext(r.Context(), "password page without the store's brand", "error", err, "host", h.logHost(r))
			}
		}
	}
	if html == nil {
		html = pages.BuiltinPasswordPage(pages.PasswordShop{}, view)
	}
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "private, no-store")
	header.Set("X-Robots-Tag", "noindex")
	header.Set("Referrer-Policy", "same-origin")
	header.Set("X-Content-Type-Options", "nosniff")
	if view.Nonce != "" {
		images := "'self' https: data:"
		fonts := "'self' https: data:"
		if !h.deps.Secure {
			images = "'self' https: http: data:"
			fonts = "'self' https: http: data:"
		}
		header.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+view.Nonce+"'; style-src 'nonce-"+view.Nonce+"'; img-src "+images+"; font-src "+fonts+"; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	}
	w.WriteHeader(http.StatusUnauthorized)
	if r.Method != http.MethodHead {
		_, _ = w.Write(html)
	}
}

// unsubscribeAction reports a subscription call whose JSON action is unsubscribe, leaving the body readable
// for the handler (at most 32 KiB, the handler's own limit).
func unsubscribeAction(r *http.Request) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32768))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	var in struct {
		Action string `json:"action"`
	}
	return json.Unmarshal(raw, &in) == nil && in.Action == "unsubscribe"
}
