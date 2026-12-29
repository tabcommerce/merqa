// Package pages renders storefront pages (architecture §5.1): route → the
// theme's resource references → one page-data read from the store's own
// database → render with no network access → HTML plus cache tags.
package pages

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/domain/siteverification"
	shared "tabcommerce.io/domain/storefront"
	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/domain/storefront/data"
	storefrontdata "tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/platform/publichttp"
	"tabcommerce.io/platform/renderworker"
	customeraccount "tabcommerce.io/storefront/internal/modules/account"
	"tabcommerce.io/storefront/internal/modules/cart"
	"tabcommerce.io/storefront/internal/modules/commerceread"
	"tabcommerce.io/storefront/internal/modules/lastgood"
	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	themefonts "tabcommerce.io/themeproto/fonts"
	"tabcommerce.io/themeproto/settings"
	themevalues "tabcommerce.io/themeproto/values"
)

const (
	// Products per listing page and per referenced collection; posts per
	// blog page.
	perPage            = 24
	collectionProducts = 12
	articlesPerPage    = 12
	// maxCacheTags keeps the Cache-Tag header within Cloudflare's limits;
	// past it the page is tagged by store only.
	maxCacheTags = 90
)

type Deps struct {
	AppExtensions    func(context.Context, uuid.UUID, string) (*themeproto.AppExtensions, error)
	Consumer         *customeraccount.Native
	Cart             *cart.Service
	CatalogReader    commerceread.Reader
	VerificationTags func(context.Context, uuid.UUID) ([]siteverification.Tag, error)
	Generation       func(context.Context, uuid.UUID) (int64, error)
	// CheckoutForm is what the store's checkout renders its inputs from in a market and language.
	CheckoutForm func(ctx context.Context, storeID uuid.UUID, sel markets.Selection) (*storeapi.CheckoutForm, error)
	// OrderPay answers what the pay page of the order a key names may show to
	// the visit: session is the customer cookie, email what the visit typed.
	OrderPay func(ctx context.Context, storeID uuid.UUID, sel markets.Selection, session, key, email string) (*storeapi.OrderPay, error)
	// Markets returns the store's market directory. Nil: no markets.
	Markets func(ctx context.Context, storeID uuid.UUID) (*data.MarketDirectory, error)
	// Fonts loads the font library families a page uses. Nil: no library
	// (font_picker settings render with their fallback).
	Fonts  func(ctx context.Context, storeID uuid.UUID, handles []string) (map[string]themefonts.FontFamily, error)
	Logger *slog.Logger
}

type Service struct {
	now  func() time.Time
	deps Deps
}

func New(deps Deps) *Service {
	return &Service{
		now:  time.Now,
		deps: deps,
	}
}

// Request is one page render.
type Request struct {
	buyerCatalog  commerceread.BuyerCatalog
	checkoutWords bool // Only include message overrides in the trusted shell snapshot.
	PreviewGrant  string
	PreviewTheme  uuid.UUID
	StoreID       uuid.UUID
	// Origin is the scheme and host the page is served on.
	Origin string
	Path   string
	Query  url.Values
	// Theme is what to render: the live theme, or a preview overlay.
	Theme themeproto.Reader
	// ThemeKey names the live theme version ("<id>/<version>"). Only pages
	// with one may be kept in the rendered page cache.
	ThemeKey string
	// HeaderContent, given the template being rendered, is printed by
	// {{ content_for_header }}. Optional.
	HeaderContent func(template string) string
	// Fresh marks a preview: its theme changes with each edit.
	Fresh bool
	// Post carries a posted form (Form): the order-received page's email
	// verification and the account forms; other pages answer 405.
	Post bool
	Form url.Values
	// CartToken is the shopper's cart cookie; Customer their customer session
	// (storefront-api "Customer sessions"), "" for a guest.
	CartToken, Customer string
	// AccountSession may also be a PG credential. Never pass it to legacy integrations.
	AccountSession string
	// Shopper is the browser, for account requests (login lockout keys on it).
	Shopper storeapi.Shopper
	// AnalyticsScript is the first-party runtime's URL on live pages; "" (previews)
	// never adds collection, whatever the shop's settings.
	AnalyticsScript  string
	DirectProof      bool
	GoogleTagEnabled bool
}

type Result struct {
	PriceValidUntil int64 // Preserve the snapshot deadline through rendering, including in-flight work.
	Dynamic         bool
	// Private pages carry a shopper's data (the order-received and account
	// pages): never cached, indexed or referred onward.
	Private bool
	// Session, when set, changes the shopper's sign-in cookies.
	Session         *SessionChange
	Status          int
	HTML            []byte
	ExtensionAssets []string
	Tags            []string
	Redirect        string
	// Checkout is set for the checkout path instead of HTML: the page is the
	// platform's trusted shell, not a theme template (architecture §7.3).
	Checkout *CheckoutPage
	// Account is set for the account addresses when the theme has no
	// customers/app: the page is the platform account center's trusted shell
	// (customer-account-pages.md).
	Account *account.Page
	// Sections holds a Section Rendering answer (Sections): markup by id,
	// unknown ids absent.
	Sections map[string][]byte
}

// ErrUpstream wraps a failed page-data read: the store's origin is down or
// misconfigured.
var ErrBadQuery = errors.New("invalid product filters")

var ErrUpstream = errors.New("store origin unavailable")

// located is a request path split into its market language and the route
// under that market's prefix.
type located struct {
	dir   *data.MarketDirectory
	sel   markets.Selection
	route Route
	ok    bool
	// refs are products the page shows beyond the theme's own references (the wishlist).
	refs []data.Ref
	// dynamic marks a redirect that follows store state (a retired market prefix): never cached.
	dynamic bool
}

// marketTheme is the theme as the located market sees it: Store default
// merged with the market's overrides (packages/contracts/theme-market-overrides.md).
// Every path that renders or reads theme files after locate uses it.
func (l located) marketTheme(ctx context.Context, reader themeproto.Reader) themeproto.Reader {
	return shared.MarketTheme(ctx, reader, l.dir, l.sel.Market)
}

// locate resolves the market prefix, then the route under it. redirect is
// the canonical URL when the path is not in canonical form.
func (s *Service) locate(ctx context.Context, req Request) (located, string, error) {
	dir := &data.MarketDirectory{}
	if s.deps.Markets != nil {
		var err error
		if dir, err = s.deps.Markets(ctx, req.StoreID); err != nil {
			return located{}, "", fmt.Errorf("%w: %v", ErrUpstream, err)
		}
	}
	if historical := shared.InactiveAccountRedirect(dir, req.Path); historical != "" {
		return located{}, withQuery(historical, req.Query), nil
	}
	if moved := shared.RetiredPrefixRedirect(dir, req.Path); moved != "" {
		return located{dynamic: true}, withQuery(moved, req.Query), nil
	}
	if req.Fresh {
		dir = shared.WithVerifiedMarketDomains(dir, nil)
	}
	if !req.Fresh {
		origin, _ := url.Parse(req.Origin)
		if origin != nil && req.Path == "/" {
			if home := shared.MarketDomainHome(dir, origin.Hostname()); home != "" && home != "/" {
				return located{}, withQuery(home, req.Query), nil
			}
		}
	}
	sel, rest, redirect := markets.Resolve(dir, req.Path)
	if !req.Fresh && sel.Market.Domain != "" {
		origin, _ := url.Parse(req.Origin)
		if origin != nil && origin.Hostname() != sel.Market.Domain {
			canonical := shared.CanonicalMarketURL(dir, sel.Market.ID, req.Path)
			if canonical == "" {
				// A path that would leave the store ("//host") is not a page.
				return located{dir: dir, sel: sel}, "", nil
			}
			return located{}, withQuery(canonical, req.Query), nil
		}
	}
	if redirect != "" {
		return located{}, withQuery(redirect, req.Query), nil
	}
	route, redirect, ok := ParseRoute(rest, req.Query)
	if redirect != "" {
		return located{}, sel.Prefix + redirect, nil
	}
	return located{dir: dir, sel: sel, route: route, ok: ok}, "", nil
}

func withQuery(target string, query url.Values) string {
	if q := query.Encode(); q != "" {
		return target + "?" + q
	}
	return target
}

// render builds worker options and globals for a located page.
func (s *Service) render(ctx context.Context, req Request, loc located, data *data.PageData, template string) (client.Options, themevalues.Bindings, []string) {
	globals, tags := bindings(data, loc.route, template, req.Origin, req.Path, req.Query)
	if req.Fresh {
		// Scoped media links may carry the preview grant.
		delete(globals, "canonical_url")
		delete(globals, "page_image")
	}
	routes := routesDrop(data.Shop.URLPrefix, shared.ShopPath)
	if loc.sel.WithdrawalEnabled() {
		routes["withdrawal_url"] = loc.sel.Prefix + "/withdrawal"
	}
	globals["routes"] = routes
	globals["consent"] = map[string]interface{}{"mode": loc.sel.ConsentMode()}
	globals["localization"] = localizationDrop(loc.dir, loc.sel, data.Shop.Locale, data.Alternates)
	locale := data.Shop.Locale
	if loc.sel.Locale != "" {
		locale = loc.sel.Locale
	}
	r := client.Options{Locale: locale, Compat: true}
	if s.deps.Fonts != nil {
		// A font the library cannot load renders with its fallback stack;
		// the page itself never fails for it.
		if handles := data.FontHandles[template]; len(handles) > 0 {
			if fonts, err := s.deps.Fonts(ctx, req.StoreID, handles); err == nil {
				r.Fonts = fonts
			} else {
				// Rendered with fallback fonts: not a page to cache.
				lastgood.Mark(ctx)
				if s.deps.Logger != nil {
					s.deps.Logger.WarnContext(ctx, "font library unavailable", "error", err)
				}
			}
		}
	}
	return r, globals, tags
}

// Page renders the page at req.Path.
func (s *Service) Page(ctx context.Context, req Request) (Result, error) {
	ctx = client.WithTenant(ctx, req.StoreID.String())
	loc, redirect, err := s.locate(ctx, req)
	if err != nil {
		return Result{}, err
	}
	// HTML follows the same preparation reserve as the cart API. Only a route
	// resolved against this store's market directory may receive it.
	if loc.ok {
		switch loc.route.Kind {
		case "cart", "checkout", "recovery", "order_pay", "order_received":
			ctx = publichttp.WithCartSlot(ctx)
		}
	}
	if head := req.consentHead(loc); head != "" {
		extra := req.HeaderContent
		req.HeaderContent = func(template string) string {
			if extra != nil {
				return head + extra(template)
			}
			return head
		}
	}
	req.Theme = loc.marketTheme(ctx, req.Theme)
	if redirect != "" {
		return Result{Status: http.StatusMovedPermanently, Redirect: redirect, Dynamic: loc.dynamic}, nil
	}
	if loc.ok && loc.route.Kind == "withdrawal" {
		return s.withdrawalPage(ctx, req, loc, false)
	}
	if loc.ok && loc.route.Kind == "recovery" {
		if req.Post {
			return Result{Status: http.StatusMethodNotAllowed, Private: true}, nil
		}
		page, err := s.checkoutShell(ctx, req, loc, s.checkoutPresentation(ctx, req.Theme))
		if err != nil {
			return Result{}, err
		}
		page.RecoveryID = loc.route.Order
		page.Analytics = false
		return Result{Status: 200, Dynamic: true, Private: true, Checkout: page}, nil
	}
	if loc.ok && loc.route.Kind == "order_received" {
		return s.orderReceived(ctx, req, loc)
	}
	if loc.ok && loc.route.Kind == "account" {
		return s.account(ctx, req, loc)
	}
	if loc.ok && loc.route.Kind == "order_pay" {
		return s.orderPay(ctx, req, loc)
	}
	if req.Post {
		return Result{Status: http.StatusMethodNotAllowed}, nil
	}
	if loc.ok && loc.route.Kind == "checkout" {
		return s.checkout(ctx, req, loc)
	}
	// Every page is rendered from the store's database as it is now: a price,
	// a stock level or an unpublished product shows at once.
	return s.renderPage(ctx, req, loc)
}

// sharedWorker lets a live theme page render in a worker kept for its store
// and theme (client.WithWorkerReuse): what such a page is rendered from is the
// same for every shopper. A preview renders a theme that changes with each
// edit, and the private kinds carry one shopper's data; they, like the account,
// checkout and order pages, get a worker of their own.
func sharedWorker(ctx context.Context, req Request, loc located) context.Context {
	if req.Fresh || req.buyerCatalog != nil || (loc.ok && shared.PrivateSectionKind(loc.route.Kind)) {
		return ctx
	}
	return client.WithWorkerReuse(ctx)
}

func (s *Service) selectBuyerCatalog(ctx context.Context, req *Request) error {
	if req.Fresh {
		return nil
	}
	catalog, err := s.deps.Cart.BuyerCatalog(ctx, req.StoreID, req.CartToken, req.Customer)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUpstream, err)
	}
	req.buyerCatalog = catalog
	return nil
}

func (req Request) protectCatalog(result Result) Result {
	if req.buyerCatalog != nil {
		result.Private, result.Dynamic, result.Tags = true, true, nil
	}
	return result
}

// renderPage resolves and renders a theme page.
func (s *Service) renderPage(ctx context.Context, req Request, loc located) (Result, error) {
	if err := s.selectBuyerCatalog(ctx, &req); err != nil {
		return Result{}, err
	}
	if !req.Fresh {
		headerSchema(ctx, req.Theme, true)
	}
	data, template, err := s.resolve(ctx, req, loc)
	if err != nil {
		return Result{}, err
	}
	if data.Route.Redirect != "" {
		target, ok := redirectTarget(data.Route.Redirect, req.Path, req.Query)
		if !ok {
			return Result{}, ErrUpstream
		}
		return req.protectCatalog(Result{Status: http.StatusMovedPermanently, Redirect: target, Dynamic: true}), nil
	}
	status := http.StatusOK
	if template == "404" {
		status = http.StatusNotFound
	}
	r, globals, tags := s.render(ctx, req, loc, data, template)
	extensionVersion := renderworker.Runtime().AppExtensionsVersion
	r.AppExtensions = s.appExtensions(ctx, extensionVersion, req, loc.route, template)
	if req.HeaderContent != nil {
		r.Header = req.HeaderContent(template)
	}
	if loc.route.Kind == "index" && status == http.StatusOK && !req.Fresh && s.deps.VerificationTags != nil {
		proofs, err := s.deps.VerificationTags(ctx, req.StoreID)
		if err != nil {
			lastgood.Mark(ctx)
		} else {
			r.Header += siteverification.Head(proofs)
		}
	}
	item, google := "", ""
	var price int64
	if p := data.Product; p != nil {
		item, price = p.ID, p.PriceMin
		for _, field := range p.CustomizationFields {
			if field.Type == "file" {
				r.Header += `<script src="/__merqa/artwork.js" defer></script>`
				break
			}
		}
		if v := p.FeedIDs["meta"]; v != "" {
			item = v
		}
		google = p.FeedIDs["google"]
		if len(p.Variants) > 0 {
			v := p.Variants[0]
			for _, candidate := range p.Variants {
				if candidate.InStock {
					v = candidate
					break
				}
			}
			for _, candidate := range p.Variants {
				if candidate.ID == req.Query.Get("variant") {
					v = candidate
					break
				}
			}
			item, price = v.ID, v.Price
			if id := v.FeedIDs["meta"]; id != "" {
				item = id
			}
			google = v.FeedIDs["google"]
			if google == "" && v.FeedIDs["meta"] != "" {
				// A mixed-rule store advertises this selected variation under its own ID on Google.
				google = v.ID
			}
		}
	}
	if data.Product != nil && req.AnalyticsScript != "" {
		r.Header += `<meta name="merqa-product-id" content="` + html.EscapeString(data.Product.ID) + `"`
		if google != "" {
			r.Header += ` data-google="` + html.EscapeString(google) + `"`
		}
		r.Header += `>`
	}
	// Other markets need not have the same number of pages.
	if status == http.StatusOK && loc.route.Page <= 1 && !req.Fresh {
		r.Header += hreflangLinks(req.Origin, data.Alternates, loc.dir)
	}
	if req.buyerCatalog == nil && status == http.StatusOK && strings.HasSuffix(req.AnalyticsScript, "&meta=1") && strings.Contains(r.Header, `<script src="/__merqa/consent.js"></script>`) {
		r.Header = funnelHead(r.Header, req.AnalyticsScript, loc.sel.Market.ID, item, data.Shop.Currency, price, data.Shop.CurrencyDecimals)
	} else {
		r.Header += AnalyticsHead(req.AnalyticsScript)
	}
	html, used, err := client.RenderPageWithPackages(sharedWorker(ctx, req, loc), req.Theme, template, globals, r)
	if err != nil && r.AppExtensions != nil && ctx.Err() == nil {
		lastgood.Mark(ctx)
		r.AppExtensions = nil
		html, err = client.RenderPage(sharedWorker(ctx, req, loc), req.Theme, template, globals, r)
	}
	if err != nil {
		return Result{}, fmt.Errorf("render %s: %w", template, err)
	}
	dynamic, cacheTags := pageCache(loc.route, req, data.Live, tags, status)
	return req.protectCatalog(Result{Status: status, HTML: html, ExtensionAssets: extensionAssets(extensionVersion, r.AppExtensions, used), Dynamic: dynamic || r.AppExtensions != nil, Tags: cacheTags, PriceValidUntil: data.PriceValidUntil}), nil
}

// Section renders one section of the page at req.Path, wrapper included —
// what the editor preview swaps in after an edit (architecture §4.4).
func (s *Service) Section(ctx context.Context, req Request, sectionID string) (Result, error) {
	ctx = client.WithTenant(ctx, req.StoreID.String())
	loc, _, err := s.locate(ctx, req)
	if err != nil {
		return Result{}, err
	}
	req.Theme = loc.marketTheme(ctx, req.Theme)
	data, template, err := s.resolve(ctx, req, loc)
	if err != nil {
		return Result{}, err
	}
	r, globals, _ := s.render(ctx, req, loc, data, template)
	// The single-section operation requires an enabled JSON template
	// instance. The batch operation also resolves layout groups and static
	// sections on Liquid templates, omitting disabled and unknown IDs.
	var instance bool
	if body, readErr := req.Theme.GetThemeFile(ctx, "templates/"+template+".json"); readErr == nil {
		if tpl, parseErr := settings.ParseTemplate(body); parseErr == nil {
			section, found := tpl.Sections[sectionID]
			instance = found && !section.Disabled
		}
	}
	var html []byte
	if instance {
		html, err = client.RenderSection(ctx, req.Theme, template, sectionID, globals, r)
	} else {
		var parts map[string][]byte
		parts, err = client.RenderSections(ctx, req.Theme, template, []string{sectionID}, globals, r)
		var found bool
		if html, found = parts[sectionID]; err == nil && !found {
			return Result{Status: http.StatusNotFound}, nil
		}
	}
	if err != nil {
		return Result{}, fmt.Errorf("render section %s: %w", sectionID, err)
	}
	return Result{Status: http.StatusOK, HTML: html}, nil
}

// resolve fetches the page data and names the template to render: the one
// matching what the route resolved to, or 404.
func (s *Service) resolve(ctx context.Context, req Request, loc located) (*data.PageData, string, error) {
	route, ok := loc.route, loc.ok
	templates, fetchRoute, err := shared.Candidates(ctx, req.Theme, route, ok)
	if err != nil {
		return nil, "", err
	}
	data, err := s.fetch(ctx, req, loc.sel.Context(), strings.TrimPrefix(req.Path, loc.sel.Prefix), fetchRoute, ok, templates, loc.refs)
	if err != nil {
		return nil, "", err
	}
	return data, shared.SelectTemplate(ctx, req.Theme, route, ok, data, req.Query, req.Fresh), nil
}

// A catalog snapshot is shared unless the request needs live data or a
// non-default listing. Full pages and fragments use the same policy and tags.
func pageCache(route Route, req Request, live bool, tags []string, status int) (bool, []string) {
	cacheTags := storeTags(req.StoreID, tags)
	switch route.Kind {
	case "cart", "search":
		return true, cacheTags
	case "collection", "shop":
		if live || !defaultCollectionListing(route, req.Query) {
			return true, cacheTags
		}
		if status == http.StatusOK {
			cacheTags = append(cacheTags, req.StoreID.String()+":"+storefrontdata.DefaultListingCacheTag)
		}
	}
	return live, cacheTags
}

func defaultCollectionListing(route Route, query url.Values) bool {
	if (route.Kind != "collection" && route.Kind != "shop") || route.Page != 1 {
		return false
	}
	for key := range query {
		if key != "market" && key != "locale" && key != "sections" && key != "section_id" {
			return false
		}
	}
	return true
}

// fetch reads the page's data in one snapshot of the store's database: the
// route plus every reference the candidate templates — the 404 one included,
// so a missing resource needs no second read — hold.
func (s *Service) fetch(ctx context.Context, req Request, mc data.Context, requestPath string, route Route, ok bool, templates []string, extra []data.Ref) (*data.PageData, error) {
	call, err := shared.DataRequest(ctx, req.Theme, route, ok, templates, req.Query, extra)
	if err != nil {
		return nil, err
	}
	call.RequestPath = requestPath
	call.Checkout = req.checkoutWords
	// A non-resource path can only match an explicit redirect, never a page by slug.
	if !ok {
		call.Route = data.Route{Kind: "missing"}
	}
	if call.Query != nil {
		norm := call.Query.Normalized()
		call.Query = &norm
	}
	reader := s.deps.CatalogReader
	reader.BuyerCatalog = req.buyerCatalog
	page, err := reader.Page(ctx, req.StoreID, mc, call)
	var invalid *storeapi.Error
	if errors.As(err, &invalid) && invalid.Status == 400 {
		return nil, ErrBadQuery
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstream, err)
	}
	page.FontHandles = call.FontHandles
	// Liquid reads the page's Custom Data exactly as CLI preview projects it.
	if err := shared.ApplyCustomData(page, call.DataPlan); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstream, err)
	}
	return page, nil
}

func storeTags(storeID uuid.UUID, tags []string) []string {
	out := []string{"store:" + storeID.String()}
	if len(tags) > maxCacheTags {
		return out
	}
	// Tags are per store: a product id alone is not unique across stores.
	for _, tag := range tags {
		out = append(out, storeID.String()+":"+tag)
	}
	return out
}

var hasTemplate = shared.HasTemplate
