package bootstrap

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	api "tabcommerce.io/api/serverruntime"
	"tabcommerce.io/platform/config"
	platformhttp "tabcommerce.io/platform/http"
)

type merchantTheme = api.MerchantTheme
type previewGrant struct {
	merchantTheme
	theme     string
	login     [32]byte
	pending   bool
	resources string
}

// A browser must first prepare a selection from Admin. The short-lived,
// one-use cookie keeps a pasted theme ID from changing anyone's storefront.
// Handles are process-local and fail closed on restart.
type singleOrigin struct {
	confirm     func(context.Context, string, string) error
	origin      string
	secure      bool
	development bool
	access      func(context.Context, string, string, bool) (merchantTheme, error)
	mu          sync.Mutex
	grants      map[string]previewGrant
}

func newSingleOrigin(origin string) *singleOrigin {
	return &singleOrigin{origin: origin, secure: strings.HasPrefix(origin, "https:"), grants: make(map[string]previewGrant)}
}

const activeCookie = "merqa_preview"
const pendingCookie = "merqa_preview_start"

func (s *singleOrigin) cookieName(key string) string {
	if s.secure {
		return "__Host-" + key
	}
	return key
}
func (s *singleOrigin) read(r *http.Request, key string) string {
	c, err := r.Cookie(s.cookieName(key))
	if err != nil {
		return ""
	}
	return c.Value
}
func (s *singleOrigin) set(w http.ResponseWriter, key, handle string) {
	cookie := &http.Cookie{Name: s.cookieName(key), Value: handle, Path: "/", Secure: s.secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if handle == "" {
		cookie.MaxAge = -1
	}
	http.SetCookie(w, cookie)
}
func (s *singleOrigin) forget(w http.ResponseWriter, r *http.Request, key string) {
	s.mu.Lock()
	delete(s.grants, s.read(r, key))
	s.mu.Unlock()
	s.set(w, key, "")
}
func (s *singleOrigin) issue(w http.ResponseWriter, key string, g previewGrant) bool {
	handle := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, v := range s.grants {
		if time.Now().After(v.Expires) || v.login == g.login && v.pending == g.pending {
			delete(s.grants, id)
		}
	}
	if len(s.grants) >= 256 {
		return false
	}
	s.grants[handle] = g
	s.set(w, key, handle)
	return true
}
func (s *singleOrigin) lookup(r *http.Request, key string) (previewGrant, bool) {
	handle := s.read(r, key)
	s.mu.Lock()
	g, ok := s.grants[handle]
	if ok && g.pending && key == pendingCookie {
		delete(s.grants, handle)
	}
	s.mu.Unlock()
	login := s.read(r, "merqa_session")
	if !ok || g.pending != (key == pendingCookie) || login == "" || sha256.Sum256([]byte(login)) != g.login || !time.Now().Before(g.Expires) {
		return previewGrant{}, false
	}
	_, err := s.access(r.Context(), login, g.theme, false)
	return g, err == nil
}
func privatePreview(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
}
func (s *singleOrigin) control(w http.ResponseWriter, r *http.Request) {
	privatePreview(w)
	w.Header().Set("Content-Type", "application/json")
	if r.Method == "GET" {
		g, ok := s.lookup(r, activeCookie)
		if !ok {
			w.WriteHeader(404)
			return
		}
		// An opaque document cannot fetch Admin. A user-activated navigation
		// can only end its own isolated preview and return to the storefront.
		if g.Sandbox && r.URL.Query().Get("leave") == "1" && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-User") == "?1" {
			s.forget(w, r, activeCookie)
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"name": g.Name, "id": g.theme})
		return
	}
	if r.Method != "POST" || r.Header.Get("Origin") != s.origin || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		w.WriteHeader(403)
		return
	}
	if r.URL.Query().Get("exit") == "1" {
		s.forget(w, r, activeCookie)
		s.forget(w, r, pendingCookie)
		w.WriteHeader(204)
		return
	}
	login := s.read(r, "merqa_session")
	theme := r.URL.Query().Get("theme")
	if login == "" || s.access == nil {
		w.WriteHeader(403)
		return
	}
	v, err := s.access(r.Context(), login, theme, true)
	if err != nil || !previewLabel.MatchString(v.Token) {
		w.WriteHeader(403)
		return
	}
	g := previewGrant{merchantTheme: v, theme: theme, login: sha256.Sum256([]byte(login)), pending: true}
	g.Expires = time.Now().Add(time.Minute)
	if !s.issue(w, pendingCookie, g) {
		w.WriteHeader(429)
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"url": "/?preview_theme_id=" + url.QueryEscape(theme), "revision_id": v.Revision})
}
func (s *singleOrigin) enter(w http.ResponseWriter, r *http.Request, q url.Values) {
	privatePreview(w)
	if r.Method != "GET" || len(q["preview_theme_id"]) != 1 || r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		w.WriteHeader(403)
		return
	}
	g, ok := s.lookup(r, pendingCookie)
	if !ok || g.theme != q.Get("preview_theme_id") {
		w.WriteHeader(403)
		return
	}
	s.set(w, pendingCookie, "")
	g.pending = false
	if g.Sandbox {
		g.resources = strings.ToLower(rand.Text())
	}
	g.Expires = time.Now().Add(2 * time.Hour)
	if !s.issue(w, activeCookie, g) {
		w.WriteHeader(429)
		return
	}
	q.Del("preview_theme_id")
	clean := url.URL{Path: r.URL.Path, RawQuery: q.Encode()}
	w.Header().Set("Location", clean.RequestURI())
	w.WriteHeader(http.StatusSeeOther)
}

func (p hostPolicy) routeShop(w http.ResponseWriter, r *http.Request, admin, store http.Handler) {
	s := p.single
	pathname := r.URL.Path
	if !strings.HasPrefix(pathname, "/") || strings.ContainsAny(pathname, "\\\x00") || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") || pathname != "/" && path.Clean(pathname) != strings.TrimSuffix(pathname, "/") {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker" {
		w.WriteHeader(403)
		return
	}
	if pathname == "/admin/preview" {
		s.control(w, r)
		return
	}
	if pathname == "/admin" || strings.HasPrefix(pathname, "/admin/") {
		tail := strings.TrimPrefix(pathname, "/admin")
		if tail == "" {
			tail = "/"
		}
		if adminPath(tail) && tail != "/oauth/authorize" {
			http.NotFound(w, r)
			return
		}
		r.URL.Path = tail
		r.URL.RawPath = ""
		r.RequestURI = r.URL.RequestURI()
		admin.ServeHTTP(w, r)
		return
	}
	if pathname == "/oauth/authorize" {
		http.Redirect(w, r, "/admin"+r.URL.RequestURI(), http.StatusSeeOther)
		return
	}
	if adminPath(pathname) {
		if !s.allowAdminWrite(w, r) {
			return
		}
		if r.Header.Get("Origin") == "null" || r.Header.Get("Sec-Fetch-Site") == "cross-site" && r.Header.Get("Sec-Fetch-Mode") != "navigate" && strings.HasPrefix(pathname, "/api/v1/") {
			w.WriteHeader(403)
			return
		}
		admin.ServeHTTP(w, r)
		return
	}
	writer := &storeWriter{ResponseWriter: w, s: s}
	r = r.WithContext(platformhttp.WithScriptSources(r.Context(), &writer.sources))
	if strings.HasPrefix(pathname, resourcePath) {
		s.serveResource(writer, r, store)
		return
	}
	if strings.HasPrefix(pathname, config.PreviewPrefix) || pathname == "/__merqa/preview.js" {
		writer.canvas = true
		p.servePreview(store, writer, r)
		return
	}
	if q := r.URL.Query(); q.Has("preview_theme_id") {
		s.enter(w, r, q)
		return
	}
	w = writer
	if s.read(r, activeCookie) != "" && !strings.HasPrefix(pathname, "/assets/") && !strings.HasPrefix(pathname, "/__merqa/") {
		privatePreview(w)
		g, ok := s.lookup(r, activeCookie)
		if !ok {
			s.forget(w, r, activeCookie)
			if r.Method != "GET" && r.Method != "HEAD" {
				w.WriteHeader(403)
				return
			}
		} else {
			if r.Method != "GET" && r.Method != "HEAD" && !strings.HasPrefix(pathname, "/api/storefront/v1/cart/") {
				w.WriteHeader(403)
				return
			}
			writer.sandbox = g.Sandbox
			prefix := ""
			if g.resources != "" {
				prefix = resourcePath + g.resources
			}
			serveIsolated(store, w, r, g.Token, true, prefix)
			return
		}
	}
	dropCookies(r.Header, append(api.AdminCookieNames(), s.cookieName(activeCookie), s.cookieName(pendingCookie)))
	store.ServeHTTP(w, r)
}
