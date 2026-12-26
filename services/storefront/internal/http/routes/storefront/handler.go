// Package storefront serves storefront pages, editor previews and (in
// development) theme assets.
package storefront

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"tabcommerce.io/domain/merchantfeed"
	shared "tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/domain/storefront/runtime"
	"tabcommerce.io/domain/themedev"
	"tabcommerce.io/platform/assetstore"
	"tabcommerce.io/platform/fence"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/renderworker"
	cartroutes "tabcommerce.io/storefront/internal/http/routes/cart"
	"tabcommerce.io/storefront/internal/modules/cachepolicy"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/events"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/modules/pages"
	"tabcommerce.io/storefront/internal/modules/seo"
	"tabcommerce.io/storefront/internal/modules/sessions"
	"tabcommerce.io/storefront/internal/modules/sites"
	"tabcommerce.io/storefront/internal/modules/themecache"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto"
)

type Deps struct {
	// PurgeBacklog checks the outbox on hosted instances.
	PurgeBacklog func(context.Context) (bool, error)
	Logger       *slog.Logger
	Sites        *sites.Service
	Themes       *themecache.Cache
	CurrentTheme bool
	DirectProof  bool
	Pages        *pages.Service
	// PreviewDomain is the parent of per-session preview hosts:
	// <token>.<PreviewDomain>.
	PreviewDomain string
	// AdminOrigin is the only origin allowed to frame previews and to talk to
	// the editor bridge.
	AdminOrigin string
	// Assets, when set, serves /assets/<sha256>/<name> from a local asset
	// store (development; production serves assets from R2).
	Assets *assetstore.Dir
	// Secure is true behind TLS (canonical URLs use https).
	Secure bool
	// AssetsOrigin is the theme assets' origin when they are served from
	// another host (ASSETS_BASE_URL); a theme's own checkout page may load
	// scripts from it.
	AssetsOrigin string
	ShopOrigin   string
	// Cart hands carts to native checkout from /checkout. CartCookies reads
	// the cart cookie and shopper the same way the cart API does.
	Cart        *cart.Service
	CartCookies cartroutes.Cookies
	// SEO, when set, serves robots.txt, sitemaps and the product feed.
	SEO *seo.Service
	// Sessions, when set, counts first-party session beacons (POST /__merqa/v).
	Sessions         *sessions.Collector
	Events           *events.Service
	BrowserShopper   func(context.Context, uuid.UUID, string) (storeapi.MarketingShopper, error)
	MarketingShopper func(context.Context, uuid.UUID, string, string) (storeapi.MarketingShopper, error)
	// EdgeCountry trusts X-Merqa-Edge-Country: every request reaching the
	// handler passed the Edge guard, and the Worker sets the header after
	// discarding any client value.
	EdgeCountry bool
}

type Handler struct {
	subscribers *subscriberCache
	deps        Deps
}

func NewHandler(deps Deps) *Handler {
	return &Handler{deps: deps, subscribers: newSubscriberCache(time.Now)}
}

func (h *Handler) Register(r chi.Router) {
	if h.deps.Assets != nil {
		r.Get("/assets/{sha}/{name}", h.asset)
	}
	r.Get("/__merqa/preview.js", h.previewJS)
	r.Get("/__merqa/receipt.js", func(w http.ResponseWriter, r *http.Request) {
		serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", checkout.ReceiptScript, checkout.ReceiptVersion)
	})
	r.Get("/__merqa/checkout.js", h.checkoutJS)
	r.Get("/__merqa/artwork.js", func(w http.ResponseWriter, r *http.Request) {
		serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", artworkJS, contentVersion(artworkJS))
	})
	r.Get("/__merqa/consent.js", h.funnelBootstrap)
	r.Get("/__merqa/consent-controls.js", func(w http.ResponseWriter, r *http.Request) {
		serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", consentControls, contentVersion(consentControls))
	})
	r.Get("/__merqa/analytics.js", h.analyticsJS)
	r.Get("/__merqa/google-tag-frame", h.googleTagFrame)
	r.Get("/__merqa/google-tag.js", func(w http.ResponseWriter, r *http.Request) {
		serveCheckoutAsset(w, r, "text/javascript; charset=utf-8", receiptTagScript, contentVersion(receiptTagScript))
	})
	r.Get("/__merqa/market-recommendation.js", h.marketRecommendationJS)
	r.Post("/__merqa/consent-keep", h.consentKeep)
	if h.deps.Cart != nil {
		r.Post("/__merqa/consent-withdraw", h.withdrawRecovery)
	}
	r.Post("/api/storefront/v1/markets/recommendation", h.marketRecommendation)
	r.Get("/__merqa/checkout.css", h.checkoutCSS)
	r.Get("/__merqa/checkout-payment.js", h.checkoutPaymentJS)
	r.Get("/__merqa/checkout-payment.css", h.checkoutPaymentCSS)
	r.Get("/__merqa/account.js", h.accountJS)
	r.Get("/__merqa/account.css", h.accountCSS)
	r.Get("/__merqa/section", h.section)
	if h.deps.Events != nil {
		r.Post("/__merqa/marketing", h.marketingObservation)
	}
	if h.deps.Sessions != nil {
		r.Post("/__merqa/v", h.visit)
		r.Post("/__merqa/consent-count", h.consentCount)
	}
	if h.deps.SEO != nil {
		r.Get("/robots.txt", h.robots)
		r.Head("/robots.txt", h.robots)
		r.Get("/sitemap.xml", h.sitemapIndex)
		r.Head("/sitemap.xml", h.sitemapIndex)
	}
	r.Get("/*", h.page)
	r.Head("/*", h.page)
	// Form posts: the order-received page's email verification (account
	// pages answer 405: they post to the account API).
	r.Post("/*", h.pagePost)
}

func requestHost(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// previewToken returns the session token when the request is on a preview
// host (<token>.<PreviewDomain>).
func (h *Handler) previewToken(r *http.Request) (string, bool) {
	if p, ok := platformhttp.PreviewFrom(r.Context()); ok {
		return p.Token, true
	}
	if h.deps.PreviewDomain == "" {
		return "", false
	}
	host := requestHost(r)
	token, ok := strings.CutSuffix(host, "."+h.deps.PreviewDomain)
	if !ok || token == "" || strings.Contains(token, ".") {
		return "", false
	}
	return token, true
}

// toPrimary sends a page request to the same path and query on the store's primary domain, as the
// edge does (edge.md "Primary domain"); a local port is kept for development hosts.
func (h *Handler) toPrimary(w http.ResponseWriter, r *http.Request, primary string) {
	target := primary
	if _, port, err := net.SplitHostPort(r.Host); err == nil {
		target = net.JoinHostPort(primary, port)
	}
	scheme := "http"
	if h.deps.Secure {
		scheme = "https"
	}
	status := http.StatusPermanentRedirect
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		status = http.StatusMovedPermanently
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, scheme+"://"+target+r.URL.RequestURI(), status)
}

func (h *Handler) origin(r *http.Request) string {
	scheme := "http"
	if h.deps.Secure {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (h *Handler) page(w http.ResponseWriter, r *http.Request) {
	if token, ok := h.previewToken(r); ok {
		h.previewPage(w, r, token)
		return
	}
	h.serve(w, r, false, nil)
}

// pagePost is a page's form (order-received email verification, account
// forms): same origin only, small.
func (h *Handler) pagePost(w http.ResponseWriter, r *http.Request) {
	w = cachepolicy.Wrap(w, r, true, nil)
	if !sameOrigin(r, h.deps.Secure) {
		http.Error(w, "This form must be sent from the store's own page.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "The form could not be read.", http.StatusBadRequest)
		return
	}
	h.serve(w, r, true, r.PostForm)
}

// sameOrigin accepts a form post only from the page's own origin: the Origin
// header when the browser sends one, else Sec-Fetch-Site.
func sameOrigin(r *http.Request, secure bool) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		scheme := "http"
		if secure {
			scheme = "https"
		}
		return origin == scheme+"://"+r.Host
	}
	return r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

func (h *Handler) serve(w http.ResponseWriter, r *http.Request, post bool, form url.Values) {
	site, err := h.deps.Sites.Host(r.Context(), requestHost(r))
	if errors.Is(err, sites.ErrUnknownHost) {
		http.Error(w, "This store does not exist.", http.StatusNotFound)
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if site.Redirect != "" {
		h.toPrimary(w, r, site.Redirect)
		return
	}
	if !post && h.deps.SEO != nil && isSEOPath(r.URL.Path) {
		if site.ProtectedPlatform() && seo.IsSitemapPage(r.URL.Path) {
			protectedSitemap(w, r)
			return
		}
		file, ok, err := h.deps.SEO.Locate(r.Context(), site.StoreID, r.URL.Path)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if ok {
			h.seoFile(w, r, site, file)
			return
		}
	}
	load := h.deps.Themes.Live
	if h.deps.CurrentTheme {
		load = h.deps.Themes.Current
	}
	live, err := load(r.Context(), site.StoreID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if !post {
		if sections, err := shared.ParseSectionRequest(r.URL.Query()); sections.Active {
			h.sections(w, r, pages.Request{
				StoreID: site.StoreID, Origin: h.origin(r), Path: r.URL.Path, Query: r.URL.Query(), Theme: live,
				CartToken: h.deps.CartCookies.Token(r), Customer: h.deps.CartCookies.AccountSession(r),
				Shopper: plainShopper(h.deps.CartCookies.Shopper(r)),
			}, fmt.Sprintf("%s/%d", live.ID, live.Version), false, sections, err)
			return
		}
	}
	container, err := h.deps.Sites.GoogleTagContainer(r.Context(), site.StoreID)
	if err != nil {
		// Rendered without the store's tag: not a page to cache.
		lastgood.Mark(r.Context())
	}
	metaEnabled, metaErr := h.deps.Sites.MetaConversionsEnabled(r.Context(), site.StoreID)
	if metaErr != nil {
		lastgood.Mark(r.Context())
	}
	marketing := h.marketingEnabled(r, site.StoreID)
	tagEnabled := merchantfeed.ValidContainer(container)
	result, err := h.deps.Pages.Page(r.Context(), pages.Request{
		DirectProof: h.deps.DirectProof, GoogleTagEnabled: tagEnabled,
		StoreID: site.StoreID, Origin: h.origin(r), Path: r.URL.Path, Query: r.URL.Query(), Theme: live,
		ThemeKey: fmt.Sprintf("%s/%d", live.ID, live.Version),
		HeaderContent: func(string) string {
			head := h.liveHeader(r, site, marketing)
			if tagEnabled {
				head += `<meta name="merqa-tag-enabled" content="1">`
			}
			return head
		},
		Post: post, Form: form, CartToken: h.deps.CartCookies.Token(r), Customer: h.deps.CartCookies.AccountSession(r), AccountSession: h.deps.CartCookies.AccountSession(r),
		Shopper:         plainShopper(h.deps.CartCookies.Shopper(r)),
		AnalyticsScript: liveAnalyticsURL(metaEnabled),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.sessionCookies(w.Header(), result.Session)
	if result.Redirect != "" {
		if result.Private || result.Dynamic {
			pageHeaders(w.Header(), result)
		} else {
			// A canonical or market redirect is the same for every shopper:
			// Edge keeps it for a minute (edge.md).
			w.Header().Set("Cache-Control", "public, max-age=0, s-maxage=60")
		}
		http.Redirect(w, r, result.Redirect, result.Status)
		return
	}
	if result.Status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
		return
	}
	if result.Checkout != nil {
		if tagEnabled && result.Checkout.Pay == nil && result.Checkout.RecoveryID == "" {
			result.Checkout.GoogleTagFrameURL = h.origin(r) + "/__merqa/google-tag-frame"
		}
		h.checkout(w, r, result.Checkout, nil, metaEnabled)
		return
	}
	if result.Account != nil {
		subscriptions := strings.TrimSuffix(r.URL.Path, "/") == result.Account.Prefix+"/account/orders" && r.URL.Query().Get("view") == "subscriptions"
		if err := writeAccountShell(w, result.Account, nil, h.deps.Secure, h.deps.DirectProof, subscriptions); err != nil {
			h.fail(w, r, err)
		}
		return
	}
	header := w.Header()
	pageHeaders(header, result)
	platformhttp.SetScriptSources(r.Context(), live.ScriptPaths(), result.ExtensionAssets)
	header.Set("X-Theme-Version", fmt.Sprintf("%s/%d", live.ID, live.Version))
	if !site.Indexable() {
		header.Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(result.Status)
	_, _ = w.Write(result.HTML)
}

// sessionCookies applies a sign-in change: the customer cookie and the
// customer's cart, or both cleared.
func (h *Handler) sessionCookies(header http.Header, change *pages.SessionChange) {
	switch {
	case change == nil:
	case change.End:
		header.Add("Set-Cookie", h.deps.CartCookies.CustomerCookie("", 0, false, time.Now()))
		header.Add("Set-Cookie", h.deps.CartCookies.Cookie(""))
	default:
		header.Add("Set-Cookie", h.deps.CartCookies.CustomerCookie(change.Session, change.Expires, change.Remember, time.Now()))
		if change.CartToken != "" { // a re-signed session (password change) keeps the cart
			header.Add("Set-Cookie", h.deps.CartCookies.Cookie(change.CartToken))
		}
	}
}

func plainShopper(s storeapi.Shopper) storeapi.Shopper {
	return storeapi.Shopper{IP: s.IP, UserAgent: s.UserAgent}
}

func pageHeaders(header http.Header, result pages.Result) {
	pageHeadersAt(header, result, time.Now())
}

func pageHeadersAt(header http.Header, result pages.Result, now time.Time) {
	header.Set("Content-Type", "text/html; charset=utf-8")
	if result.Status == http.StatusNotFound {
		header.Set("X-Robots-Tag", "noindex")
	}
	switch {
	case result.Private:
		header.Set("Cache-Control", "private, no-store")
		header.Set("X-Robots-Tag", "noindex")
		header.Set("Referrer-Policy", "same-origin")
		return
	case result.Dynamic:
		header.Set("Cache-Control", "no-store")
	default:
		ttl := 60
		if result.Status == http.StatusOK {
			ttl = 3600
		}
		if result.PriceValidUntil != 0 {
			// Floor the remaining duration. A render begun before T may finish after it.
			ttl = min(ttl, int(time.Unix(result.PriceValidUntil, 0).Sub(now)/time.Second))
		}
		if ttl < 1 {
			header.Set("Cache-Control", "no-store")
		} else {
			policy := fmt.Sprintf("public, max-age=0, s-maxage=%d", ttl)
			if result.PriceValidUntil != 0 {
				// The price deadline caps the whole cache lifetime, including stale responses.
				policy += ", must-revalidate"
			}
			header.Set("Cache-Control", policy)
		}
	}
	header.Set("Cache-Tag", strings.Join(result.Tags, ","))
}

func (h *Handler) liveHeader(r *http.Request, site sites.Site, marketing bool) string {
	var b strings.Builder
	b.WriteString(`<meta name="generator" content="Merqa">`)
	if marketing {
		b.WriteString(`<meta name="merqa-marketing-events" content="1">`)
	}
	if h.deps.DirectProof {
		b.WriteString(`<script src="/__merqa/challenge/client.js" defer></script>`)
	}
	if h.deps.EdgeCountry {
		b.WriteString(`<script src="/__merqa/market-recommendation.js" defer></script>`)
	}
	return b.String()
}

// previewTheme loads what a preview session renders: the saved theme at its
// current version, with an editor session's unsaved documents on top.
func (h *Handler) previewTheme(r *http.Request, token string) (sites.Preview, themeproto.Reader, *themecache.Theme, error) {
	session, err := h.deps.Sites.Preview(r.Context(), token)
	if err != nil {
		return sites.Preview{}, nil, nil, err
	}
	version := session.PinnedVersion
	if session.Kind == "editor" {
		version, err = h.deps.Sites.ThemeVersion(r.Context(), session.StoreID, session.ThemeID)
	}
	if err != nil || version < 1 {
		return sites.Preview{}, nil, nil, sites.ErrPreviewExpired
	}
	saved, err := h.deps.Themes.Load(r.Context(), session.StoreID, session.ThemeID, version)
	if err != nil {
		return sites.Preview{}, nil, nil, err
	}
	var reader themeproto.Reader = saved
	if session.Kind == "editor" && len(session.Overlay) > 0 {
		reader = themeproto.OverlayReader{Base: saved, Files: session.Overlay}
	}
	return session, reader, saved, nil
}

// previewHeaders: never cached or indexed, framed only by the Admin, and no
// Referer — the URL carries the capability.
func (h *Handler) previewHeaders(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("X-Robots-Tag", "noindex, nofollow")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", "frame-ancestors "+h.deps.AdminOrigin+"; worker-src 'none'")
}

func (h *Handler) previewPage(w http.ResponseWriter, r *http.Request, token string) {
	h.previewHeaders(w)
	session, reader, saved, err := h.previewTheme(r, token)
	if errors.Is(err, sites.ErrPreviewExpired) {
		http.Error(w, "This preview link has expired.", http.StatusGone)
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// The bridge refreshes the page with __merqa_seq: wait until that overlay
	// sequence is applied, as for sections.
	if raw := r.URL.Query().Get("__merqa_seq"); raw != "" {
		var want int64
		if _, err := fmt.Sscan(raw, &want); err != nil {
			http.Error(w, "bad __merqa_seq", http.StatusBadRequest)
			return
		}
		if session.Sequence < want {
			w.WriteHeader(http.StatusConflict)
			return
		}
	}
	query := r.URL.Query()
	query.Del("__merqa_seq")
	if sections, err := shared.ParseSectionRequest(query); sections.Active {
		h.sections(w, r, pages.Request{
			StoreID: session.StoreID, Origin: h.origin(r), Path: r.URL.Path, Query: query, Theme: reader,
			Fresh: true, PreviewGrant: session.CustomDataGrant, PreviewTheme: session.ThemeID,
		}, "", true, sections, err)
		return
	}
	// The template is the one actually rendered: a content path is a page,
	// the blog or an article, and a missing resource renders 404.
	// The form script comes with the page: a form section added in the editor is patched in, and scripts in
	// patched markup never run.
	preview, _ := sites.CurrentPreview(r.Context())
	headerContent := func(template string) string {
		return `<meta name="robots" content="noindex, nofollow">` + runtime.EditorBridgeHead(runtime.EditorBridgeConfig{
			Resources: preview.Resources, PathPrefix: preview.Prefix, EditorOrigin: h.deps.AdminOrigin, Session: session.ID.String(), Sequence: session.Sequence, Template: template,
		}, "/__merqa/preview.js") + `<script src="/__merqa/form.js" defer></script>`
	}
	result, err := h.deps.Pages.Page(r.Context(), pages.Request{
		StoreID: session.StoreID, Origin: h.origin(r), Path: r.URL.Path, Query: query, Theme: reader,
		HeaderContent: headerContent, Fresh: true, PreviewGrant: session.CustomDataGrant, PreviewTheme: session.ThemeID,
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if result.Redirect != "" {
		http.Redirect(w, r, result.Redirect, http.StatusFound)
		return
	}
	if result.Checkout != nil {
		result.Checkout.Prefix = preview.Prefix + result.Checkout.Prefix
		result.Checkout.Takeover = previewMarkup(r, result.Checkout.Takeover)
		h.checkout(w, r, result.Checkout, &checkoutPreview{AdminOrigin: h.deps.AdminOrigin, Session: session.ID.String(), Sequence: session.Sequence}, false)
		return
	}
	if result.Account != nil {
		result.Account.Prefix = preview.Prefix + result.Account.Prefix
		if err := writeAccount(w, result.Account, &account.Preview{AdminOrigin: h.deps.AdminOrigin, Session: session.ID.String(), Sequence: session.Sequence}, h.deps.Secure, false); err != nil {
			h.fail(w, r, err)
		}
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	platformhttp.SetScriptSources(r.Context(), saved.ScriptPaths(), nil)
	w.WriteHeader(result.Status)
	_, _ = w.Write(previewMarkup(r, result.HTML))
}

// section renders one section for the editor bridge. seq is the overlay
// sequence the editor is waiting for: 409 until it has been applied.
func (h *Handler) section(w http.ResponseWriter, r *http.Request) {
	token, ok := h.previewToken(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.previewHeaders(w)
	session, reader, _, err := h.previewTheme(r, token)
	if errors.Is(err, sites.ErrPreviewExpired) {
		http.Error(w, "This preview has expired.", http.StatusGone)
		return
	}
	if err != nil {
		h.fail(w, r, err)
		return
	}
	query := r.URL.Query()
	var want int64
	if _, err := fmt.Sscan(query.Get("seq"), &want); err != nil || want < 0 {
		http.Error(w, "seq is required", http.StatusBadRequest)
		return
	}
	if session.Sequence < want {
		w.WriteHeader(http.StatusConflict)
		return
	}
	target, err := url.Parse(query.Get("path"))
	if err != nil || !strings.HasPrefix(target.Path, "/") || target.Host != "" {
		http.Error(w, "path must be a site path", http.StatusBadRequest)
		return
	}
	result, err := h.deps.Pages.Section(r.Context(), pages.Request{
		StoreID: session.StoreID, Origin: h.origin(r), Path: target.Path, Query: target.Query(), Theme: reader, Fresh: true, PreviewGrant: session.CustomDataGrant, PreviewTheme: session.ThemeID,
	}, query.Get("section"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if result.Status != http.StatusOK {
		w.WriteHeader(result.Status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(previewMarkup(r, result.HTML))
}

func (h *Handler) previewJS(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.previewToken(r); !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(runtime.EditorBridge)
}

// asset serves a stored body by its hash. The URL's file name picks the
// type, and every stored body is reachable under any name, so a body is
// served only under a type its bytes are valid for: the rules a theme upload
// of that type passes (themedev.CheckAssetContent). Other names, including
// types no theme may store (HTML, XML), are 404; the type is always set, so
// nothing is sniffed.
func (h *Handler) asset(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	ctype := themedev.MIME(name)
	file, err := h.deps.Assets.Path(chi.URLParam(r, "sha"))
	if ctype == "" || err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	body, ok := assetBody(f, name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Content-addressed: the URL changes whenever the bytes do. Public and
	// loaded from other origins (fonts are fetched in CORS mode), as in production.
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", ctype)
	if path.Ext(name) != ".js" {
		// Opened as a page (an SVG above all), an asset runs nothing on the
		// store's origin. Scripts keep no policy: workers would inherit it.
		w.Header().Set("Content-Security-Policy", assetPolicy)
	}
	http.ServeContent(w, r, "", time.Time{}, body)
}

const assetPolicy = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; sandbox"

// assetBody is f's content to serve as name, if its bytes are valid for
// name's type. Text types are read whole and served from memory; binary
// types are checked by their leading bytes and served from f.
func assetBody(f *os.File, name string) (io.ReadSeeker, bool) {
	info, err := f.Stat()
	if err != nil || info.Size() > themeproto.MaxAssetBytes {
		return nil, false
	}
	n := int64(themedev.AssetContentPrefix(name))
	if n == 0 || n > info.Size() {
		n = info.Size()
	}
	head := make([]byte, n)
	if _, err := io.ReadFull(f, head); err != nil || themedev.CheckAssetContent(name, head) != nil {
		return nil, false
	}
	if n == info.Size() {
		return bytes.NewReader(head), true
	}
	return f, true
}

// logHost names the host for logs; preview hosts carry a session token.
func (h *Handler) logHost(r *http.Request) string {
	if _, ok := h.previewToken(r); ok {
		return "(preview)"
	}
	return requestHost(r)
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.Is(err, fence.ErrLost):
		w.Header().Set("Retry-After", "1")
		http.Error(w, "This store is temporarily unavailable. Please try again shortly.", http.StatusServiceUnavailable)
	case r.Context().Err() != nil && errors.Is(err, context.Canceled):
		// The visitor left before the page was ready (a closed tab, a scanner dropping its
		// connections): nobody to answer, and nothing wrong with the store to report.
	case errors.Is(err, publichttp.ErrHostBusy):
		busy(w, "origin")
	case errors.Is(err, renderworker.ErrBusy):
		busy(w, "render")
	case errors.Is(err, seo.ErrNotFound):
		w.Header().Set("Cache-Control", "public, max-age=0, s-maxage=60")
		http.Error(w, "Not found.", http.StatusNotFound)
	case errors.Is(err, pages.ErrBadQuery):
		http.Error(w, "Invalid product filters.", http.StatusBadRequest)
	case errors.Is(err, commerceread.ErrUnavailable), errors.Is(err, pages.ErrUpstream), errors.Is(err, seo.ErrUpstream):
		h.deps.Logger.WarnContext(r.Context(), "store origin unavailable", "error", err, "host", h.logHost(r))
		w.Header().Set("Retry-After", "30")
		http.Error(w, "This store is temporarily unavailable. Please try again shortly.", http.StatusServiceUnavailable)
	case errors.Is(err, themecache.ErrNoLiveTheme):
		http.Error(w, "This store has not published a theme yet.", http.StatusServiceUnavailable)
	case lastgood.Unreachable(err):
		// PostgreSQL cannot be reached and nothing recent enough stands in for it.
		h.deps.Logger.WarnContext(r.Context(), "storefront database unreachable", "error", err, "host", h.logHost(r))
		w.Header().Set("Retry-After", "5")
		http.Error(w, "This store is temporarily unavailable. Please try again shortly.", http.StatusServiceUnavailable)
	default:
		h.deps.Logger.ErrorContext(r.Context(), "storefront render failed", "error", err, "host", h.logHost(r), "path", r.URL.Path)
		http.Error(w, "Something went wrong.", http.StatusInternalServerError)
	}
}

// Edge does not replay an overloaded region's read on the central origin.
func busy(w http.ResponseWriter, source string) {
	w.Header().Set("X-Merqa-Busy", source)
	w.Header().Set("Retry-After", "1")
	http.Error(w, "This store is busy. Please try again shortly.", http.StatusServiceUnavailable)
}

func (h *Handler) marketingEnabled(r *http.Request, store uuid.UUID) bool {
	enabled, err := h.deps.Sites.EmailMarketingEnabled(r.Context(), store)
	if err != nil {
		lastgood.Mark(r.Context())
	}
	return enabled
}
