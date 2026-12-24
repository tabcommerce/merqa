package account

import (
	"encoding/json"
	"fmt"
	"html/template"
	"maps"
	"strings"

	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/domain/storefront/checkout/wording"
	"tabcommerce.io/themeproto/settings"
)

// Logo is the header image and its display box in pixels (Height 0: size unknown).
type Logo struct {
	Src    string `json:"src"`
	Width  int    `json:"width"`
	Height int    `json:"height,omitempty"`
}

// Policy is a store policy page linked in the footer; Type (privacy, terms, …) lets the consent controls link the
// privacy policy.
type Policy struct {
	Type  string `json:"type,omitempty"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Page is what the account shell needs. The theme contributes only data: its
// brand settings, header logo and customer.* translations.
type Page struct {
	RegistrationNotice template.HTML
	ConsentHead        string
	// ConsentWords is the theme's consent.* words for the platform consent controls (ConsentWords), "" for none.
	ConsentWords string
	ShopName     string
	// Prefix is the market URL prefix; Market and LocaleCode select the same
	// context on the account API.
	Prefix, Market, LocaleCode string
	// Locale is the BCP 47 tag (lang, Intl); Dir is ltr or rtl.
	Locale, Dir string
	Brand       checkout.Brand
	Logo        *Logo
	Policies    []Policy
	// Strings are the theme's customer.* translations, keys without the prefix.
	Strings map[string]string
	// MenuLinks are the links of the navigation menu config/accounts.json names.
	MenuLinks []settings.AccountLink
	// Branding is the Checkout and accounts branding (config/checkout.json);
	// Brand already includes it. Its own page colours and logo position apply
	// here as on the checkout.
	Branding settings.CheckoutBranding
	// OrderStatusBlocks are the Order status page's static content blocks:
	// config/checkout.json's order_status (CheckoutLayout.EffectiveBlocks,
	// so their content is sanitized), shown above the order's status.
	OrderStatusBlocks []settings.CheckoutBlock
}

// LogoCenter centres the header's logo (Branding logo_position).
func (p Page) LogoCenter() bool { return p.Branding.LogoPosition == "center" }

// LogoRight puts the header's logo at its end (Branding logo_position).
func (p Page) LogoRight() bool { return p.Branding.LogoPosition == "right" }

// Preview is the theme editor's session the page runs in: only that Admin
// may frame it, the app answers only its messages and runs on sample data.
type Preview struct {
	AdminOrigin string `json:"admin_origin"`
	Session     string `json:"session"`
	Sequence    int64  `json:"sequence"`
}

// Config is what the app reads from the page (data-config).
type Config struct {
	RegistrationNotice template.HTML `json:"registration_notice_html,omitempty"`
	ShopName           string        `json:"shop_name"`
	// Logo is the header's logo, shown on the sign-in card (nil: the shop name).
	Logo       *Logo             `json:"logo,omitempty"`
	Prefix     string            `json:"prefix"`
	Market     string            `json:"market"`
	LocaleCode string            `json:"locale_code"`
	Locale     string            `json:"locale"`
	HomeURL    string            `json:"home_url"`
	CartURL    string            `json:"cart_url"`
	Wishlist   string            `json:"wishlist_url"`
	LogoutURL  string            `json:"logout_url"`
	Strings    map[string]string `json:"strings"`
	// Preview runs the app on built-in sample data with no API calls (editor previews, merqa theme dev).
	Preview bool `json:"preview"`
	// Editor is the theme editor session of a preview (nil in merqa theme dev).
	Editor *Preview               `json:"editor,omitempty"`
	Links  []settings.AccountLink `json:"links"`
	// OrderStatusBlocks are drawn on the Order status page (Page.OrderStatusBlocks); never null.
	OrderStatusBlocks []settings.CheckoutBlock `json:"order_status_blocks"`
}

// Config is the page data for the app. preview is set on editor previews and in merqa theme dev; editor only on editor previews.
func (p Page) Config(preview bool, editor *Preview) Config {
	strings := make(map[string]string, len(p.Strings)+18)
	for _, k := range []string{"attachments", "downloads", "get_file", "find_downloads", "download_failed", "downloading", "download_pending", "download_expired", "download_exhausted", "download_unavailable", "download_revoked", "remaining_downloads", "download_expires", "downloads_sent", "download_email", "downloads_loading", "downloads_empty"} {
		strings[k] = wording.Default(p.LocaleCode, "order_received."+k)
	}
	maps.Copy(strings, p.Strings)
	links := p.MenuLinks
	if links == nil {
		links = []settings.AccountLink{}
	}
	blocks := p.OrderStatusBlocks
	if blocks == nil {
		blocks = []settings.CheckoutBlock{}
	}
	return Config{RegistrationNotice: p.RegistrationNotice, OrderStatusBlocks: blocks, ShopName: p.ShopName, Prefix: p.Prefix, Market: p.Market, LocaleCode: p.LocaleCode, Locale: p.Locale,
		HomeURL: p.Prefix + "/", CartURL: p.Prefix + "/cart", Wishlist: p.Prefix + "/account/wishlist", LogoutURL: p.Prefix + "/account/logout",
		Logo: p.Logo, Strings: strings, Preview: preview || editor != nil, Editor: editor, Links: links}
}

// Label is the theme's string for key, else fallback.
func (p Page) Label(key, fallback string) string {
	if v := p.Strings[key]; v != "" {
		return v
	}
	return fallback
}

// BrandCSS is the checkout brand (with the theme's Checkout and accounts
// branding) as custom properties: the per-surface colours the account pages
// draw (--merqa-ac-header-*, --merqa-ac-main-*, --merqa-ac-section-* for cards and
// sections, --merqa-signin-*; checkout.Brand.Palette), and the general ones
// (--merqa-bg, --merqa-text, --merqa-link …) set to the account main surface's.
func (p Page) BrandCSS() template.CSS {
	b := p.Brand
	b.FixedPanels = false
	pal := b.Palette()
	main, section := pal["ac-main"], pal["ac-section"]
	return b.CSS() + template.CSS(fmt.Sprintf(":root{--merqa-bg:%s;--merqa-surface:%s;--merqa-text:%s;--merqa-link:%s;--merqa-canvas-text:%s}",
		main["bg"], section["bg"], section["text"], section["link"], main["text"]))
}

// Strings picks the customer.* translations out of a theme locale.
func Strings(translations map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range translations {
		if name, ok := strings.CutPrefix(key, "customer."); ok {
			out[name] = value
		}
	}
	return out
}

// consentKeys are the theme's consent.* words the platform consent controls show (consent-controls.js KEYS).
var consentKeys = []string{"title", "text", "accept", "reject", "manage", "analytics", "analytics_text", "marketing", "marketing_text", "save", "settings", "policy", "gpc"}

// ConsentWords is the JSON object of the theme locale's consent.* words the checkout and account shells pass to the
// platform consent controls (storefront-consent.md "Admin and theme handoff"), so a merchant's wording reaches those
// pages; "" when the theme has none.
func ConsentWords(translations map[string]string) string {
	words := map[string]string{}
	for _, key := range consentKeys {
		if v := strings.TrimSpace(translations["consent."+key]); v != "" {
			words[key] = v
		}
	}
	if len(words) == 0 {
		return ""
	}
	raw, err := json.Marshal(words)
	if err != nil {
		return ""
	}
	return string(raw)
}
