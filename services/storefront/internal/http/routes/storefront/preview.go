package storefront

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/html"

	"tabcommerce.io/storefront/internal/modules/sites"
)

// Static shell dependencies carry no session data. Keep this list exact:
// unknown paths also match the theme page renderer.
func previewStatic(path string) bool {
	switch path {
	case "/__merqa/preview.js", "/__merqa/form.js", "/__merqa/checkout.js", "/__merqa/checkout.css", "/__merqa/checkout-payment.js", "/__merqa/checkout-payment.css", "/__merqa/receipt.js", "/__merqa/account.js", "/__merqa/account.css", "/__merqa/consent-controls.js":
		return true
	}
	return false
}

func (h *Handler) servePreview(next http.Handler, w http.ResponseWriter, r *http.Request, token string) {
	h.previewHeaders(w)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	if r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker" {
		http.Error(w, "Forbidden", 403)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/__merqa/v" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(204)
		return
	}
	out := &previewWriter{ResponseWriter: w, h: h}
	if r.Method == "GET" && previewStatic(r.URL.Path) {
		r.Header.Del("Cookie")
		next.ServeHTTP(out, r)
		return
	}
	ctx, err := h.deps.Sites.AuthorizePreview(r.Context(), token, h.deps.ShopOrigin, h.origin(r), strings.HasPrefix(r.URL.Path, "/media/"))
	if errors.Is(err, sites.ErrPreviewExpired) {
		http.Error(w, "This preview has expired.", 410)
		return
	}
	if err != nil {
		http.Error(w, "Preview unavailable", http.StatusServiceUnavailable)
		return
	}
	preview, _ := sites.CurrentPreview(ctx)
	out.session = preview.ID.String()
	out.prefix = preview.Prefix
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && cleanStripeReturn(out, r) {
		return
	}
	h.deps.CartCookies.IsolatePreview(r, out.session)
	next.ServeHTTP(out, r.WithContext(ctx))
}

// Keep another handler's stricter CSP intact and apply privacy even on
// immutable assets, conditional responses and internal redirects.
type previewWriter struct {
	http.ResponseWriter
	h               *Handler
	session, prefix string
	sent            bool
}

func (p *previewWriter) WriteHeader(status int) {
	if p.sent {
		return
	}
	p.sent = true
	h := p.Header()
	h.Del("Cache-Tag")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Add("Content-Security-Policy", "base-uri 'self'; worker-src 'none'; frame-ancestors "+p.h.deps.AdminOrigin)
	p.h.deps.CartCookies.PreviewResponse(h, p.session)
	if dest := h.Get("Location"); dest != "" && p.prefix != "" {
		if u, err := url.Parse(dest); err == nil && u.Host == "" && u.Scheme == "" && strings.HasPrefix(dest, "/") && !strings.HasPrefix(dest, "//") && !strings.HasPrefix(dest, p.prefix+"/") {
			h.Set("Location", p.prefix+dest)
		}
	}
	p.ResponseWriter.WriteHeader(status)
}
func (p *previewWriter) Write(b []byte) (int, error) {
	p.WriteHeader(200)
	return p.ResponseWriter.Write(b)
}

// previewMarkup scopes navigation before parsing, including open-in-new-tab and
// HTML returned for section swaps, scopes the native media a merchant's own HTML
// shows (rich text), and drops autofocus: browsers refuse it in the
// editor's cross-origin frame and report an error. Script, style and text bytes
// stay untouched.
func previewMarkup(r *http.Request, body []byte) []byte {
	preview, ok := sites.CurrentPreview(r.Context())
	if !ok {
		return body
	}
	z := html.NewTokenizer(bytes.NewReader(body))
	var out bytes.Buffer
	out.Grow(len(body))
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			return out.Bytes()
		}
		raw := z.Raw()
		if kind == html.StartTagToken || kind == html.SelfClosingTagToken {
			name, _ := z.TagName()
			link := preview.Prefix != "" && (string(name) == "a" || string(name) == "area")
			if link || bytes.Contains(raw, []byte("/media/")) || bytes.Contains(bytes.ToLower(raw), []byte("autofocus")) {
				// TagName consumes the tokenizer's current attribute cursor. Parse
				// this one start tag independently so other tags stay byte-identical.
				tag := html.NewTokenizer(bytes.NewReader(raw))
				tag.Next()
				t := tag.Token()
				count := len(t.Attr)
				t.Attr = slices.DeleteFunc(t.Attr, func(a html.Attribute) bool { return a.Key == "autofocus" })
				changed := len(t.Attr) != count
				for i, a := range t.Attr {
					if a.Key == "src" || a.Key == "poster" {
						t.Attr[i].Val = sites.MediaURL(r.Context(), a.Val)
						changed = changed || t.Attr[i].Val != a.Val
						continue
					}
					if !link || a.Key != "href" || !strings.HasPrefix(a.Val, "/") || strings.HasPrefix(a.Val, "//") || strings.HasPrefix(a.Val, preview.Prefix+"/") || strings.Contains(a.Val, "\\") {
						continue
					}
					t.Attr[i].Val = preview.Prefix + a.Val
					changed = true
				}
				if changed {
					out.WriteString(t.String())
					continue
				}
			}
		}
		out.Write(raw)
	}
}
