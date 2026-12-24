package bootstrap

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"tabcommerce.io/platform/config"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/membudget"
)

// adminFiles serves the built Admin below /admin: its hashed assets, and the
// console's page for every other address. The console refuses all framing.
func adminFiles(dir string) (http.Handler, error) {
	if dir == "" {
		return http.NotFoundHandler(), nil
	}
	files := os.DirFS(dir)
	index, err := fs.Stat(files, "index.html")
	if err != nil || !index.Mode().IsRegular() {
		return nil, fmt.Errorf("ADMIN_DIST_DIR requires an index.html")
	}
	assets := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if name := strings.TrimPrefix(r.URL.Path, "/"); strings.HasPrefix(name, "assets/") {
			entry, err := fs.Stat(files, name)
			if err != nil || !entry.Mode().IsRegular() {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			assets.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("X-Frame-Options", "DENY")
		http.ServeFileFS(w, r, files, "index.html")
	}), nil
}

// routes answers the probes on every host and hands everything else to the surfaces, if any.
func routes(lifetime context.Context, ping func(context.Context) error, surfaces http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if lifetime.Err() != nil || ping(ctx) != nil || lifetime.Err() != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	if surfaces != nil {
		mux.Handle("/", writeDeadline(surfaces, 10*time.Second))
	}
	return mux
}

// byHost reserves administration and preview sessions for the canonical host.
func byHost(hosts hostPolicy, admin, store, feeds, ugc http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := hosts.surface(r.Host)
		if target == noSurface && hostName(r.Host) != hosts.preview.Host && hosts.custom != nil && hosts.custom(r.Context(), hostName(r.Host)) {
			target = storeSurface
		}
		switch target {
		case shopSurface, storeSurface:
			if (hosts.feeds == "" || hostName(r.Host) == hosts.feeds) && strings.HasPrefix(r.URL.Path, "/f/") {
				feeds.ServeHTTP(w, r)
				return
			}
			if target == shopSurface {
				hosts.routeShop(w, r, admin, store)
				return
			}
			if strings.HasPrefix(r.URL.Path, config.PreviewPrefix) {
				http.NotFound(w, r)
				return
			}
			store.ServeHTTP(w, r)
		case ugcSurface:
			ugc.ServeHTTP(w, r)
		case feedSurface:
			if !strings.HasPrefix(r.URL.Path, "/f/") {
				http.NotFound(w, r)
				return
			}
			feeds.ServeHTTP(w, r)
		default:
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "this host is not served here", http.StatusMisdirectedRequest)
		}
	})
}

// adminHandler is the Admin surface: services/api under /api/ and for the uploads under /media/ (to
// signed-in members only), the console everywhere else.
func adminHandler(console http.Handler, api *http.Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/f/") || r.URL.Path == "/api/bridge" || strings.HasPrefix(r.URL.Path, "/api/bridge/") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/mcp" || r.URL.Path == discoveryPath || r.URL.Path == protectedPath || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/media/") || wooPath(r.URL.Path) || r.URL.Path == hostSignInPath {
			serveWith(api, w, r)
			return
		}
		console.ServeHTTP(w, r)
	})
}

func wooPath(path string) bool {
	return path == "/wp-json/wc/v3" || strings.HasPrefix(path, "/wp-json/wc/v3/")
}

// hostSignInPath is where the Merqa Host console posts its sign-in ticket (host-sso.md); the API
// answers it, with 404 on an instance that trusts no control plane.
const hostSignInPath = "/auth/host"
const protectedPath = "/.well-known/oauth-protected-resource/mcp"
const discoveryPath = "/.well-known/oauth-authorization-server"

// adminPath reports a path that belongs to the Admin surface: the console's old /admin mount,
// the Host sign-in and every API but the storefront's own.
func adminPath(path string) bool {
	if path == "/mcp" || path == discoveryPath || path == protectedPath || strings.HasPrefix(path, "/oauth/") || wooPath(path) || path == "/admin" || strings.HasPrefix(path, "/admin/") || path == hostSignInPath {
		return true
	}
	return (path == "/api" || strings.HasPrefix(path, "/api/")) && !strings.HasPrefix(path, "/api/storefront/")
}

// storeHandler is the storefront surface. It mounts nothing of the Admin, and the Admin's cookies
// (which a browser also sends to another port of the same host) never reach theme or app code.
func storeHandler(store *http.Server, adminCookies []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if adminPath(r.URL.Path) {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		dropCookies(r.Header, adminCookies)
		serveWith(store, w, r)
	})
}

// dropCookies removes the named cookies from the request's Cookie header, leaving the rest as sent.
func dropCookies(header http.Header, names []string) {
	var kept []string
	dropped := false
	for _, line := range header.Values("Cookie") {
		var pairs []string
		for pair := range strings.SplitSeq(line, ";") {
			name, _, _ := strings.Cut(pair, "=")
			if slices.Contains(names, strings.TrimSpace(name)) {
				dropped = true
			} else if pair = strings.TrimSpace(pair); pair != "" {
				pairs = append(pairs, pair)
			}
		}
		if len(pairs) > 0 {
			kept = append(kept, strings.Join(pairs, "; "))
		}
	}
	if !dropped {
		return
	}
	header.Del("Cookie")
	if len(kept) > 0 {
		header["Cookie"] = kept
	}
}

// Preserve request cancellation and HTTP context values alongside the service's isolated renderer.
type requestContext struct {
	context.Context
	runtime context.Context
}

func (c requestContext) Value(key any) any {
	if v := c.Context.Value(key); v != nil {
		return v
	}
	return c.runtime.Value(key)
}

// serveWith runs the request on a composed service's handler with that service's base context.
func serveWith(server *http.Server, w http.ResponseWriter, r *http.Request) {
	server.Handler.ServeHTTP(w, r.WithContext(requestContext{r.Context(), server.BaseContext(nil)}))
}

var previewLabel = regexp.MustCompile(`^[a-z0-9]{1,63}$`)

// Check the original authority before removing the capability. storeHandler
// must see the logical path to enforce its Admin exclusions.
func (p hostPolicy) servePreview(store http.Handler, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Security-Policy", "worker-src 'none'; frame-ancestors "+p.single.origin)
	if !strings.EqualFold(r.Host, p.preview.Authority) {
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}
	var token string
	if rest, ok := strings.CutPrefix(r.URL.Path, config.PreviewPrefix); ok {
		label, tail, found := strings.Cut(rest, "/")
		logical := "/" + tail
		if !found || !previewLabel.MatchString(label) || !strings.HasPrefix(r.URL.EscapedPath(), config.PreviewPrefix+label+"/") ||
			strings.ContainsAny(logical, "\\\x00") || strings.Contains(strings.ToLower(r.URL.EscapedPath()), "%2f") ||
			path.Clean(logical) != strings.TrimSuffix(logical, "/") && logical != "/" || strings.HasPrefix(logical, config.PreviewPrefix) {
			http.NotFound(w, r)
			return
		}
		token = label
		r.URL.Path = logical
		r.URL.RawPath = ""
		r.RequestURI = r.URL.RequestURI()
	}
	// Even on the shop hostname the only cookie reaching the preview
	// boundary is its separately authenticated guest cart.
	serveIsolated(store, w, r, token, false, "")
}
func serveIsolated(store http.Handler, w http.ResponseWriter, r *http.Request, token string, merchant bool, resources string) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	r.Header.Del("Authorization")
	r.Header.Del("Cart-Token")
	for _, cookie := range cookies {
		if strings.HasPrefix(cookie.Name, "__Host-merqa_cart_preview_") || strings.HasPrefix(cookie.Name, "merqa_cart_preview_") {
			r.AddCookie(cookie)
		}
	}
	ctx := platformhttp.WithFixedPreview(membudget.WithBackground(r.Context()), token)
	if merchant {
		ctx = platformhttp.WithMerchantPreview(ctx, token, resources)
	}
	store.ServeHTTP(w, r.WithContext(ctx))
}
