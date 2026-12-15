package pages

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/starter"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
	themevalues "tabcommerce.io/themeproto/values"
)

var defaultWithdrawalLabels = sync.OnceValue(func() map[string]map[string]string {
	defaults := make(map[string]map[string]string)
	for _, locale := range []string{"en.default", "de", "fr", "es", "ar", "ja", "nl", "pl", "it", "pt", "sv", "da", "nb", "fi", "cs"} {
		raw, err := starter.LocaleFile(locale)
		var labels struct{ Withdrawal map[string]string }
		if err == nil && json.Unmarshal(raw, &labels) == nil {
			defaults[locale] = labels.Withdrawal
		}
	}
	return defaults
})

func withdrawalLabels(locale string, edits map[string]string) map[string]string {
	all := defaultWithdrawalLabels()
	english := all["en.default"]
	var defaults map[string]string
	// The theme's own fallback order, so nn_NO and no reach the Bokmål labels.
	for _, candidate := range settings.LocaleCandidates(locale) {
		if defaults = all[candidate]; len(defaults) > 0 {
			break
		}
	}
	if len(defaults) == 0 {
		defaults = english
	}
	labels := make(map[string]string, len(defaults))
	for key, value := range defaults {
		// LoadLocale fills missing keys with the theme's English fallback.
		if edited := edits["withdrawal."+key]; edited != "" && edited != english[key] {
			value = edited
		}
		labels[key] = value
	}
	return labels
}

func footerPolicies(policies []data.Policy, loc located, translations map[string]string) []data.Policy {
	if !loc.sel.WithdrawalEnabled() {
		return policies
	}
	return append(slices.Clone(policies), data.Policy{Title: withdrawalLabels(loc.sel.Locale, translations)["entry"], URL: loc.sel.Prefix + "/withdrawal"})
}

func (s *Service) withdrawalPage(ctx context.Context, req Request, loc located, protected bool) (Result, error) {
	result := Result{Status: http.StatusNotFound, Private: true, Dynamic: true}
	if !loc.sel.WithdrawalEnabled() || req.Fresh {
		return result, nil
	}
	if req.Post {
		result.Status = http.StatusMethodNotAllowed
		return result, nil
	}
	language, _, _ := strings.Cut(strings.ReplaceAll(loc.sel.Locale, "_", "-"), "-")
	edits, _ := settings.LoadLocale(ctx, req.Theme, loc.sel.Locale)
	labels := withdrawalLabels(loc.sel.Locale, edits)
	reference := req.Query.Get("order")
	if len([]rune(reference)) > 160 {
		reference = ""
	}
	direction := "ltr"
	if language == "ar" {
		direction = "rtl"
	}
	home := loc.sel.Prefix + "/"
	page := map[string]any{"language": language, "direction": direction, "market": loc.sel.Market.ID, "locale": loc.sel.Locale, "order_reference": reference, "labels": labels, "direct_proof": req.DirectProof, "home_url": home}
	bindings := themevalues.Bindings{"withdrawal": page}
	if !protected && hasTemplate(ctx, req.Theme, "withdrawal") {
		// The store's own page: its layout with the store's header and footer, so a shopper recognises the store and
		// can get back to it. No analytics: the address may carry an order number.
		if html, err := s.withdrawalThemePage(ctx, req, loc, page); err == nil {
			result.HTML, result.Status = html, http.StatusOK
			return result, nil
		} else if s.deps.Logger != nil {
			s.deps.Logger.WarnContext(ctx, "withdrawal page rendered without the store's header and footer", "error", err)
		}
		// The store could not be read: the same template, bare.
		if html, err := client.RenderPage(ctx, req.Theme, "withdrawal", bindings, client.Options{Locale: loc.sel.Locale}); err == nil {
			result.HTML, result.Status = html, http.StatusOK
			return result, nil
		}
	}
	// A protected store, older theme or broken custom template gets only the
	// stock form. No merchant layout, snippet, app embed or order data enters it;
	// it names the store when the store can be read, and links home either way.
	if shell, err := s.brandShellLocated(ctx, req, loc); err == nil && shell.ShopName != "" {
		page["shop_name"] = shell.ShopName
	}
	stock, err := starter.WithdrawalTemplate()
	if err != nil {
		return Result{}, err
	}
	// Render the trusted standalone document in an isolated snapshot.
	// The worker supplies settings by default, which would select the themed layout.
	reader := themeproto.OverlayReader{Base: themeproto.NoopReader{}, Files: map[string][]byte{
		"templates/withdrawal.liquid": append([]byte("{% layout none %}{% assign settings = nil %}"), stock...),
	}}
	result.HTML, err = client.RenderPage(ctx, reader, "withdrawal", bindings)
	result.Status = http.StatusOK
	return result, err
}

// PublicWithdrawalPage renders the one declaration page a password-protected
// storefront can serve before admission. It never dispatches to a theme page.
func (s *Service) PublicWithdrawalPage(ctx context.Context, req Request) (Result, error) {
	ctx = client.WithTenant(ctx, req.StoreID.String())
	loc, _, err := s.locate(ctx, req)
	if err != nil {
		return Result{}, err
	}
	if !loc.ok || loc.route.Kind != "withdrawal" {
		return Result{Status: http.StatusNotFound, Private: true}, nil
	}
	req.Theme = loc.marketTheme(ctx, req.Theme)
	return s.withdrawalPage(ctx, req, loc, true)
}

// withdrawalThemePage renders the theme's withdrawal template in its layout with the store's page data (shop, routes,
// menus, header and footer groups), as any page; the withdrawal binding is the page's own.
func (s *Service) withdrawalThemePage(ctx context.Context, req Request, loc located, page map[string]any) ([]byte, error) {
	data, err := s.fetch(ctx, req, loc.sel.Context(), "/", Route{Kind: "index", Page: 1}, true, []string{"withdrawal"}, loc.refs)
	if err != nil {
		return nil, err
	}
	r, globals, _ := s.render(ctx, req, loc, data, "withdrawal")
	globals["withdrawal"] = page
	if req.HeaderContent != nil {
		r.Header = req.HeaderContent("withdrawal")
	}
	return client.RenderPage(ctx, req.Theme, "withdrawal", globals, r)
}
