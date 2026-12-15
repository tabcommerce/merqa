package storefront

import (
	"errors"
	"net/http"
	"strings"

	"tabcommerce.io/storefront/internal/modules/seo"
	"tabcommerce.io/storefront/internal/modules/sites"
)

// robots.txt, the sitemap index and sitemap pages (contract storefront-seo.md).

func (h *Handler) robots(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.previewToken(r); ok {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
		return
	}
	site, ok := h.seoSite(w, r)
	if !ok {
		return
	}
	body, err := h.deps.SEO.Robots(r.Context(), site.StoreID, h.origin(r), site.Indexable())
	h.seoRespond(w, r, site, "text/plain; charset=utf-8", body, err)
}

func (h *Handler) sitemapIndex(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.previewToken(r); ok {
		http.NotFound(w, r)
		return
	}
	site, ok := h.seoSite(w, r)
	if !ok {
		return
	}
	if site.ProtectedPlatform() {
		protectedSitemap(w, r)
		return
	}
	body, err := h.deps.SEO.Index(r.Context(), site.StoreID, h.origin(r))
	h.seoRespond(w, r, site, "application/xml; charset=utf-8", body, err)
}

func protectedSitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Cache-Control", "private, no-store")
	http.NotFound(w, r)
}

// seoFile serves a located sitemap page.
func (h *Handler) seoFile(w http.ResponseWriter, r *http.Request, site sites.Site, file seo.File) {
	body, err := h.deps.SEO.Sitemap(r.Context(), site.StoreID, h.origin(r), file)
	h.seoRespond(w, r, site, "application/xml; charset=utf-8", body, err)
}

func (h *Handler) seoSite(w http.ResponseWriter, r *http.Request) (sites.Site, bool) {
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if errors.Is(err, sites.ErrUnknownHost) {
		http.Error(w, "This store does not exist.", http.StatusNotFound)
		return sites.Site{}, false
	}
	if err != nil {
		h.fail(w, r, err)
		return sites.Site{}, false
	}
	return site, true
}

func (h *Handler) seoRespond(w http.ResponseWriter, r *http.Request, site sites.Site, contentType string, body []byte, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	seoHeaders(w.Header(), site, contentType)
	_, _ = w.Write(body)
}

// seoHeaders: public and purged with the store's pages (the Edge shortens
// s-maxage); a host that redirects to the primary is not indexed.
func seoHeaders(header http.Header, site sites.Site, contentType string) {
	header.Set("Content-Type", contentType)
	header.Set("Cache-Control", "public, max-age=0, s-maxage=3600")
	header.Set("Cache-Tag", "store:"+site.StoreID.String())
	if !site.Indexable() {
		header.Set("X-Robots-Tag", "noindex")
	}
}

// isSEOPath: only names ending in .xml can be sitemap pages.
func isSEOPath(path string) bool { return strings.HasSuffix(path, ".xml") }
