package bootstrap

import (
	"net/http"
	"regexp"
	"sort"
	"strings"

	"tabcommerce.io/platform/externalapp"
	platformhttp "tabcommerce.io/platform/http"
)

// Never grant the whole asset namespace. A path must identify an immutable
// JavaScript asset of the rendered theme, not a user upload or a draft URL.
var scriptAsset = regexp.MustCompile(`^/assets/[0-9a-f]{64}/[A-Za-z0-9._-]+\.[jJ][sS]$`)

func (s *singleOrigin) storeScripts(assets, extensions []string) string {
	origin := s.origin
	paths := []string{origin + "/__merqa/"}
	for _, p := range assets {
		if scriptAsset.MatchString(p) {
			paths = append(paths, origin+p)
		}
	}
	// Keep the existing theme and runtime policy intact even when many
	// publishers use long paths. Earlier published placements take priority.
	if len(extensions) > 0 {
		budget := 4096
		seen := map[string]bool{}
		for _, asset := range extensions {
			dir, ok := externalapp.ScriptDirectory(asset, s.development)
			if !ok || seen[dir] || len(dir)+1 > budget {
				continue
			}
			budget -= len(dir) + 1
			seen[dir] = true
			paths = append(paths, dir)
		}
	}
	sort.Strings(paths)
	return "script-src " + strings.Join(paths, " ") + "; object-src 'none'; base-uri 'none'; worker-src " + origin + "/__merqa/challenge/worker.js"
}

type storeWriter struct {
	http.ResponseWriter
	s                     *singleOrigin
	canvas, sandbox, sent bool
	sources               platformhttp.ScriptSources
}

func (w *storeWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *storeWriter) WriteHeader(code int) {
	if w.sent {
		return
	}
	w.sent = true
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	if w.sandbox {
		h.Add("Content-Security-Policy", "sandbox allow-scripts allow-forms; worker-src 'none'")
	}
	if w.canvas {
		privatePreview(w)
		h.Add("Content-Security-Policy", "sandbox allow-scripts allow-forms; worker-src 'none'; frame-ancestors "+w.s.origin)
		// Only bearer-scoped documents are readable by their opaque editor
		// frame. No credentials or Admin routes are forwarded on this surface.
		h.Set("Access-Control-Allow-Origin", "*")
		h.Del("Access-Control-Allow-Credentials")
	}
	// The platform analytics frame already uses an opaque sandbox and a
	// hash-pinned bootstrap. It must be frameable by the store.
	policy := h.Get("Content-Security-Policy")
	if strings.Contains(h.Get("Content-Type"), "text/html") && !strings.HasPrefix(policy, "sandbox allow-scripts; default-src 'none'; script-src 'sha256-") {
		// The server-rendered password form already has a stricter nonce-only policy.
		if code != http.StatusUnauthorized || !strings.HasPrefix(policy, "default-src 'none'; script-src 'nonce-") {
			var extensions []string
			if !w.canvas && !w.sandbox && policy == "" && (code == http.StatusOK || code == http.StatusNotFound) {
				extensions = w.sources.ExtensionAssets
			}
			scripts := w.s.storeScripts(w.sources.Paths, extensions)
			// Only the platform checkout and subscription shells opt in to Stripe.
			if strings.HasPrefix(policy, "default-src 'none'; script-src 'self' https://js.stripe.com https://*.js.stripe.com;") {
				scripts = strings.Replace(scripts, "script-src ", "script-src https://js.stripe.com https://*.js.stripe.com ", 1)
			}
			h.Add("Content-Security-Policy", scripts)
		}
		if !w.canvas {
			h.Add("Content-Security-Policy", "frame-ancestors 'none'")
		}
		h.Set("Cache-Control", "private, no-store")
		h.Del("Cache-Tag")
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *storeWriter) Write(data []byte) (int, error) {
	if !w.sent {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(data))
		}
		w.WriteHeader(200)
	}
	return w.ResponseWriter.Write(data)
}
