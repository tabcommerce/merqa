package storefront

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"tabcommerce.io/platform/assetstore"
)

// Theme assets are public and content-addressed. Pages load them from
// another origin (production serves them from the Admin host), and fonts
// are fetched in CORS mode, so every asset answer allows any origin.
func TestDevelopmentAssetsAllowCrossOriginFonts(t *testing.T) {
	store := &assetstore.Dir{Root: t.TempDir()}
	body := []byte("wOF2\x00\x01\x00\x00" + strings.Repeat("\x00", 60))
	sum := sha256.Sum256(body)
	if err := store.Put(sum, body); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewHandler(Deps{Assets: store}).Register(r)
	req := httptest.NewRequest(http.MethodGet, "/assets/"+hex.EncodeToString(sum[:])+"/inter-latin.woff2", nil)
	req.Header.Set("Origin", "http://demo.localhost:8081")
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "font/woff2" || res.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("status %d, headers %v", res.Code, res.Header())
	}
}

// The URL's file name picks the type an asset is served as, so every stored
// body is reachable under any name. A body is served only under a type its
// bytes are valid for (the rules a theme upload of that type passes), always
// with an explicit type and nosniff; anything else is 404.
func TestAssetCannotBeServedUnderAnotherType(t *testing.T) {
	store := &assetstore.Dir{Root: t.TempDir()}
	put := func(body string) string {
		sum := sha256.Sum256([]byte(body))
		if err := store.Put(sum, []byte(body)); err != nil {
			t.Fatal(err)
		}
		return hex.EncodeToString(sum[:])
	}
	font := put("wOF2\x00\x01\x00\x00" + strings.Repeat("\x00", 60))
	css := put("body { color: red; }")
	html := put("<!doctype html><html><body><script>alert(document.cookie)</script></body></html>")
	svg := put(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	png := put("\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 40))
	malformed := put(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script>`)

	r := chi.NewRouter()
	NewHandler(Deps{Assets: store}).Register(r)
	get := func(sha, name string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/assets/"+sha+"/"+name, nil))
		return res
	}

	for _, c := range []struct{ sha, name string }{
		{font, "x.svg"}, {font, "x.js"}, {font, "x.css"}, {font, "x.png"},
		{css, "x.svg"}, {css, "x.woff2"}, {css, "x.html"},
		{html, "x.html"}, {html, "x"}, {html, "x.htm"}, {html, "x.svg"}, {html, "x.xml"}, {html, "x.unknown"},
		{png, "x.svg"}, {png, "x.jpg"},
		{svg, "x.png"}, {svg, "x.xhtml"},
		{malformed, "x.svg"},
	} {
		if res := get(c.sha, c.name); res.Code != http.StatusNotFound {
			t.Errorf("%s as %s: status %d, Content-Type %q", c.sha[:8], c.name, res.Code, res.Header().Get("Content-Type"))
		}
	}

	for _, c := range []struct{ sha, name, ctype string }{
		{font, "inter-n4-latin.woff2", "font/woff2"},
		{css, "base.css", "text/css; charset=utf-8"},
		{css, "notes.txt", "text/plain; charset=utf-8"},
		{css, "base.js", "text/javascript; charset=utf-8"},
		{svg, "icon.svg", "image/svg+xml"},
		{png, "logo.png", "image/png"},
	} {
		res := get(c.sha, c.name)
		if res.Code != http.StatusOK || res.Header().Get("Content-Type") != c.ctype || res.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s as %s: status %d, headers %v", c.sha[:8], c.name, res.Code, res.Header())
		}
	}
	// An SVG opened as a page cannot run its scripts on the store's origin.
	if csp := get(svg, "icon.svg").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("svg Content-Security-Policy = %q", csp)
	}
}
