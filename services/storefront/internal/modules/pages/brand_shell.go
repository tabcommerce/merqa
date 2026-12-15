package pages

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"strings"

	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto/client"
	"tabcommerce.io/themeproto/settings"
)

// BrandShell carries a store's resolved branding, logo, bundled font CSS, locale
// translations, and policies for platform-hosted pages outside the theme layout
// (password page, review composer, newsletter confirmation).
type BrandShell struct {
	ShopName       string
	Locale         string
	Dir            string
	Logo           *Logo
	IconURL        string
	CoverURL       string
	PrimaryColor   string
	Brand          Brand
	BrandCSS       template.CSS
	HomeURL        string
	WithdrawalLink *data.Policy
	Policies       []data.Policy
	Translations   map[string]string
}

// Protected is the shell a password-protected store shows on the pages it keeps open without the password
// (the review and newsletter unsubscribe pages, storefront-password.md): no store policy links, like the
// password page, except the withdrawal link a protected store keeps reachable.
func (b *BrandShell) Protected() *BrandShell {
	if b == nil {
		return nil
	}
	out := *b
	out.Policies = nil
	if b.WithdrawalLink != nil {
		link := *b.WithdrawalLink
		out.Policies = []data.Policy{link}
		out.WithdrawalLink = &out.Policies[0]
	}
	return &out
}

// BrandShell loads the store's shop metadata, header/brand logo, theme settings,
// bundled font CSS, and locale translations in a single page-data read.
func (s *Service) BrandShell(ctx context.Context, req Request) (*BrandShell, error) {
	ctx = client.WithTenant(ctx, req.StoreID.String())
	loc, _, err := s.locate(ctx, req)
	if err != nil {
		return nil, err
	}
	req.Theme = loc.marketTheme(ctx, req.Theme)
	return s.brandShellLocated(ctx, req, loc)
}

func (s *Service) brandShellLocated(ctx context.Context, req Request, loc located) (*BrandShell, error) {
	logoRef, logoWidth := headerLogo(ctx, req.Theme)
	var refs []data.Ref
	if logoRef != nil {
		refs = append(refs, *logoRef)
	}
	data, err := s.fetch(ctx, req, loc.sel.Context(), "/", Route{Kind: "index", Page: 1}, true, nil, refs)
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
	brand := brandForTheme(ctx, req.Theme, global, data.Shop)
	dir := "ltr"
	if d, ok := languageDrop(code, nil)["dir"].(string); ok && d != "" {
		dir = d
	}
	lang := strings.ReplaceAll(code, "_", "-")
	if lang == "" {
		lang = "en"
	}
	homeURL := loc.sel.Prefix + "/"
	if homeURL == "" {
		homeURL = "/"
	}
	shell := &BrandShell{
		ShopName:     data.Shop.Name,
		Locale:       lang,
		Dir:          dir,
		Logo:         checkoutLogo(logoRef, logoWidth, data),
		Brand:        brand,
		BrandCSS:     brand.CSS(),
		HomeURL:      homeURL,
		Policies:     footerPolicies(data.Shop.Policies, loc, translations),
		Translations: translations,
	}
	if len(shell.Policies) > len(data.Shop.Policies) {
		shell.WithdrawalLink = &shell.Policies[len(shell.Policies)-1]
	}
	if b := data.Shop.Brand; b != nil {
		shell.PrimaryColor = b.Colors.Primary
		if b.SquareLogo != nil {
			shell.IconURL = b.SquareLogo.Src
		}
		if b.CoverImage != nil {
			shell.CoverURL = b.CoverImage.Src
		}
	}
	return shell, nil
}

// RandomNonce returns a URL-safe random CSP nonce for inline <style> tags.
func RandomNonce() string {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// BrandShellView builds template bindings for platform-hosted HTML pages, falling back to
// neutral defaults when shell is nil.
func BrandShellView(shell *BrandShell, nonce string) map[string]any {
	lang, dir, shopName, homeURL := "en", "ltr", "Store", "/"
	var logo *Logo
	var iconURL string
	var policies []data.Policy
	brandCSS := checkout.BrandOf(nil).CSS()
	if shell != nil {
		if shell.Locale != "" {
			lang = shell.Locale
		}
		if shell.Dir == "rtl" {
			dir = "rtl"
		}
		if shell.ShopName != "" {
			shopName = shell.ShopName
		}
		if shell.HomeURL != "" {
			homeURL = shell.HomeURL
		}
		logo = shell.Logo
		iconURL = shell.IconURL
		policies = shell.Policies
		if shell.BrandCSS != "" {
			brandCSS = shell.BrandCSS
		}
	}
	return map[string]any{
		"Lang":     lang,
		"Dir":      dir,
		"ShopName": shopName,
		"HomeURL":  homeURL,
		"Logo":     logo,
		"IconURL":  iconURL,
		"Policies": policies,
		"BrandCSS": brandCSS,
		"Nonce":    nonce,
	}
}
