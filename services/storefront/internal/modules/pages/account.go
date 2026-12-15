package pages

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

// SessionChange is what a page did to the shopper's sign-in: the end of the
// customer session. The handler turns it into cookies. (Sign-in happens on
// the account API.)
type SessionChange struct {
	Session  string
	Expires  int64
	Remember bool
	// CartToken is the customer's cart after a sign-in; "" keeps the cart cookie.
	CartToken string
	// End drops the customer and cart cookies.
	End bool
}

// AppTemplate is the template a theme ships to take the account area over.
const AppTemplate = "customers/app"

// account serves the account URLs on the store domain
// (packages/contracts/customer-account-pages.md): every account address is
// the same page, the theme's customers/app when it has one, else the
// platform account center; the browser routes and reads the account API.
// logout/ signs out here; wishlist/ is the account center's for a
// signed-in customer and the theme's page for a guest.
func (s *Service) account(ctx context.Context, req Request, loc located) (Result, error) {
	req.Customer = req.AccountSession
	switch loc.route.Path {
	case "logout":
		return s.logout(ctx, req, loc)
	case "wishlist":
		if req.Post {
			return Result{Status: http.StatusMethodNotAllowed}, nil
		}
		return s.wishlistPage(ctx, req, loc)
	}
	if req.Post {
		return Result{Status: http.StatusMethodNotAllowed}, nil
	}
	if hasTemplate(ctx, req.Theme, AppTemplate) {
		return s.renderAccount(ctx, req, loc, accountPage{template: AppTemplate}, nil)
	}
	page, err := s.accountShell(ctx, req, loc)
	if err != nil {
		return Result{}, err
	}
	return Result{Status: http.StatusOK, Dynamic: true, Private: true, Account: page}, nil
}

func (s *Service) logout(ctx context.Context, req Request, loc located) (Result, error) {
	if req.Customer != "" {
		if err := s.deps.Consumer.Logout(ctx, req.StoreID, req.Customer); err != nil {
			// The browser is signed out either way; the session ends when it expires.
			s.deps.Logger.WarnContext(ctx, "customer logout did not reach the store", "store_id", req.StoreID)
		}
	}
	return Result{Status: http.StatusSeeOther, Redirect: loc.sel.Prefix + "/", Private: true, Session: &SessionChange{End: true}}, nil
}

// wishlistPage renders customers/wishlist with the signed-in customer's list
// (or the guest's, from the address).
func (s *Service) wishlistPage(ctx context.Context, req Request, loc located) (Result, error) {
	if req.Customer == "" {
		// A guest's list is kept in the browser; the page shows what is still published.
		return s.wishlist(ctx, req, loc, nil)
	}
	state, err := s.deps.Consumer.Session(ctx, req.StoreID, req.Customer)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrUpstream, err)
	}
	if state.Ended {
		// Signed out elsewhere, email changed, or the customer is gone: a guest from now on.
		return s.wishlist(ctx, req, loc, &SessionChange{End: true})
	}
	// A signed-in customer's wishlist is a page of the account center (the
	// theme's customers/app when it ships one), which reads the saved ids privately.
	if hasTemplate(ctx, req.Theme, AppTemplate) {
		return s.renderAccount(ctx, req, loc, accountPage{template: AppTemplate}, nil)
	}
	page, err := s.accountShell(ctx, req, loc)
	if err != nil {
		return Result{}, err
	}
	return Result{Status: http.StatusOK, Dynamic: true, Private: true, Account: page}, nil
}

// accountShell is the platform account center's page data: the shop from
// page data, the theme's brand, logo, customer.* strings and
// config/accounts.json, with the branding logo and menu resolved in the same
// call. The account center always shows its own header (as Shopify's customer
// accounts).
func (s *Service) accountShell(ctx context.Context, req Request, loc located) (*account.Page, error) {
	layout, err := settings.LoadAccountsLayout(ctx, req.Theme)
	if err != nil && s.deps.Logger != nil {
		s.deps.Logger.WarnContext(ctx, "accounts layout unreadable; using defaults", "error", err)
	}
	// Checkout and accounts branding lives in config/checkout.json and is shared with the checkout.
	// So do the Order status page's blocks (order_status).
	checkoutLayout := s.loadCheckoutLayout(ctx, req.Theme)
	branding := checkoutLayout.Branding
	logo, logoWidth := brandingLogo(ctx, req.Theme, branding)
	var refs []data.Ref
	if logo != nil {
		refs = append(refs, *logo)
	}
	menu, hasMenu := layout.MenuRef()
	if hasMenu {
		refs = append(refs, data.Ref{Kind: menu.Kind, ID: menu.ID})
	}
	data, err := s.fetch(ctx, req, loc.sel.Context(), "", Route{Kind: "index", Page: 1}, true, nil, refs)
	if err != nil {
		return nil, err
	}
	global, err := settings.LoadSettings(ctx, req.Theme)
	if err != nil {
		global = map[string]interface{}{}
	}
	code := data.Shop.Locale
	if loc.sel.Locale != "" {
		code = loc.sel.Locale
	}
	translations, err := settings.LoadLocale(ctx, req.Theme, code)
	if err != nil {
		translations = map[string]string{}
	}
	page := &account.Page{RegistrationNotice: data.Shop.RegistrationPrivacyNotice(), ConsentHead: req.consentHead(loc), ConsentWords: account.ConsentWords(translations), ShopName: data.Shop.Name, Prefix: loc.sel.Prefix, Market: loc.sel.Market.ID, LocaleCode: loc.sel.Locale,
		Locale: strings.ReplaceAll(code, "_", "-"), Dir: "ltr", Brand: brandForTheme(ctx, req.Theme, global, data.Shop).WithBrandingFonts(branding, themeAssetURL(ctx, req.Theme), s.brandingFonts(ctx, req.StoreID, branding)), Strings: account.Strings(translations),
		Branding: branding, OrderStatusBlocks: checkoutLayout.EffectiveBlocks()["order_status"]}
	if hasMenu {
		page.MenuLinks = menuLinks(data.Resources.Menus, menu.ID)
	}
	if l := checkoutLogo(logo, logoWidth, data); l != nil {
		page.Logo = &account.Logo{Src: l.Src, Width: l.Width, Height: l.Height}
	}
	for _, p := range footerPolicies(data.Shop.Policies, loc, translations) {
		page.Policies = append(page.Policies, account.Policy{Type: p.Type, Title: p.Title, URL: p.URL})
	}
	if dir, ok := languageDrop(code, nil)["dir"].(string); ok {
		page.Dir = dir
	}
	return page, nil
}

type accountPage struct {
	template string
	// wishlist lists these products (the page's refs) as the theme's `wishlist`.
	wishlist *wishlistPage
}

// renderAccount renders a private theme page under /account (the
// wishlist, or the theme's customers/app). customer is the signed-in
// customer the wishlist page may show; customers/app gets none.
func (s *Service) renderAccount(ctx context.Context, req Request, loc located, page accountPage, customer *storeapi.Customer) (Result, error) {
	data, template, err := s.resolve(ctx, req, loc)
	if err != nil {
		return Result{}, err
	}
	if template != "404" {
		template = page.template
		if !hasTemplate(ctx, req.Theme, template) {
			s.deps.Logger.Warn("theme has no template for this page, rendering 404", "store_id", req.StoreID, "template", template, "path", req.Path)
			template = "404"
		}
	}
	status := http.StatusOK
	if template == "404" {
		status = http.StatusNotFound
	}
	r, globals, _ := s.render(ctx, req, loc, data, template)
	if customer != nil {
		globals["customer"] = customerDrop(*customer)
	}
	if page.wishlist != nil {
		globals["wishlist"] = wishlistDrop(data, *page.wishlist)
	}
	if req.HeaderContent != nil {
		r.Header = req.HeaderContent(template)
	}
	r.Header += AnalyticsHead(req.AnalyticsScript)
	html, err := client.RenderPage(ctx, req.Theme, template, globals, r)
	if err != nil {
		return Result{}, fmt.Errorf("render %s: %w", template, err)
	}
	return Result{Status: status, HTML: html, Dynamic: true, Private: true}, nil
}

// customerDrop is the theme's `customer`, with Shopify's field names.
func customerDrop(c storeapi.Customer) map[string]interface{} {
	name := strings.TrimSpace(c.FirstName + " " + c.LastName)
	if name == "" {
		name = c.DisplayName
	}
	return map[string]interface{}{"id": c.ID, "email": c.Email, "first_name": c.FirstName, "last_name": c.LastName, "name": name, "display_name": c.DisplayName}
}

func limit(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// maxAccountMenuLinks is how many of a menu's links the account navigation shows.
const maxAccountMenuLinks = 5

// menuLinks are the first top-level links of a menu the account navigation
// can show (a store path or https address), or none
// when the menu no longer exists.
func menuLinks(menus []data.Menu, id string) []settings.AccountLink {
	out := []settings.AccountLink{}
	for _, m := range menus {
		if m.ID != id {
			continue
		}
		for _, item := range m.Items {
			label := []rune(strings.TrimSpace(item.Title))
			if len(label) == 0 || !settings.AccountURL(item.URL) {
				continue
			}
			if len(label) > 40 {
				label = label[:40]
			}
			out = append(out, settings.AccountLink{Label: string(label), URL: item.URL})
			if len(out) == maxAccountMenuLinks {
				break
			}
		}
	}
	return out
}
