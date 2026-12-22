package bootstrap

import (
	"net/http"
	"regexp"
	"strings"
	"time"
)

const resourcePath = "/__preview-resources/"

var resourceMedia = regexp.MustCompile(`^/media/[a-f0-9]{64}/[^/]+$`)

// Opaque documents cannot send a merchant login. Give each isolated preview
// an independent, revocable handle for native media and an empty guest cart.
// Never hand the browser the underlying preview session or accept a buyer cart.
func (s *singleOrigin) serveResource(w *storeWriter, r *http.Request, store http.Handler) {
	privatePreview(w)
	id, tail, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, resourcePath), "/")
	logical := "/" + tail
	if !ok || id == "" || (logical != "/api/storefront/v1/cart" && !resourceMedia.MatchString(logical)) || (r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS") {
		http.NotFound(w, r)
		return
	}
	var token string
	s.mu.Lock()
	for _, g := range s.grants {
		if g.Sandbox && !g.pending && g.resources == id && time.Now().Before(g.Expires) {
			token = g.Token
			break
		}
	}
	s.mu.Unlock()
	if token == "" {
		http.NotFound(w, r)
		return
	}
	w.canvas = true
	if r.Method == "OPTIONS" {
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(204)
		return
	}
	r.URL.Path = logical
	r.URL.RawPath = ""
	r.RequestURI = r.URL.RequestURI()
	r.Header.Del("Cookie")
	serveIsolated(store, w, r, token, true, resourcePath+id)
}
