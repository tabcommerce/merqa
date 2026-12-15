package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/fonts"
	"tabcommerce.io/themeproto/refs"
)

// CheckoutLayoutPath is the theme's say over the self-built checkout page
// (packages/contracts/checkout-layout.md).
const CheckoutLayoutPath = "config/checkout.json"

// CheckoutLayout is the Branding shared by the checkout family and the
// account center, and content blocks on the checkout page. Everything else on
// the checkout page belongs to the platform's trusted shell.
type CheckoutLayout struct {
	Branding CheckoutBranding           `json:"branding"`
	Blocks   map[string][]CheckoutBlock `json:"blocks,omitempty"`
	// ExternalOrigins are the third-party origins a theme that takes the
	// checkout over may load scripts, frames and requests from: the payment
	// page's script inventory (checkout-takeover.md).
	ExternalOrigins []string `json:"external_origins"`
}

// CheckoutBranding is the look of the checkout family and the account
// center, set in the theme editor's Checkout and accounts branding. Every key
// is optional; an empty one keeps what the theme's settings give.
type CheckoutBranding struct {
	// Logo is an image reference shown instead of the theme's logo, at LogoWidth (40–240, default 120).
	Logo      json.RawMessage `json:"logo,omitempty"`
	LogoWidth int             `json:"logo_width,omitempty"`
	// LogoPosition is left (default), center or right in the checkout family's header.
	LogoPosition string `json:"logo_position,omitempty"`
	// Colors are the shared colours (Shopify's checkout and accounts
	// configuration "colors": accent, buttons, form controls, critical).
	Colors BrandingColors `json:"colors,omitzero"`
	// Checkout, CustomerAccounts and SignIn are the per-surface colours
	// (Shopify's checkout header, main, order summary and footer; customer
	// accounts header and main; sign-in). Every colour is #rrggbb or empty: an
	// empty background follows the surface it sits on, an empty text is
	// derived for readability from its background (the storefront's
	// derivation).
	Checkout         CheckoutSurfaces `json:"checkout,omitzero"`
	CustomerAccounts AccountSurfaces  `json:"customer_accounts,omitzero"`
	SignIn           SignInColors     `json:"sign_in,omitzero"`
	// FieldStyle is outlined (default: fields on the page colour) or filled (a light fill); colors.control wins.
	FieldStyle string `json:"field_style,omitempty"`
	// Fonts are font library handles as font_picker settings save them
	// ("inter_n4", architecture §4.4.1): the pages load that family's files.
	HeadingFont string `json:"heading_font,omitempty"`
	BodyFont    string `json:"body_font,omitempty"`
	// CornerRadius is 4–10 px (the range the checkout draws); nil keeps the theme's.
	CornerRadius *int `json:"corner_radius,omitempty"`
}

// BrandingSurface is one surface's colours: an empty background follows the
// surface it sits on, an empty text is derived from the background.
type BrandingSurface struct {
	Background string `json:"background,omitempty"`
	Text       string `json:"text,omitempty"`
}

// BrandingColors are the shared colours: Accent (links, checkboxes, focus),
// Button and ButtonText (the primary button; an empty text is derived from
// the button), Control (the form fields' background; empty: the surface's,
// or a light fill when field_style is filled) and Critical (errors).
type BrandingColors struct {
	Accent     string `json:"accent,omitempty"`
	Button     string `json:"button,omitempty"`
	ButtonText string `json:"button_text,omitempty"`
	Control    string `json:"control,omitempty"`
	Critical   string `json:"critical,omitempty"`
}

// CheckoutSurfaces are the checkout family's surfaces (checkout and thank you).
type CheckoutSurfaces struct {
	Header       BrandingSurface `json:"header,omitzero"`
	Main         BrandingSurface `json:"main,omitzero"`
	OrderSummary BrandingSurface `json:"order_summary,omitzero"`
	Footer       BrandingSurface `json:"footer,omitzero"`
}

// AccountSurfaces are the customer account pages' surfaces; their cards and
// sections are derived from Main (Shopify's section styling).
type AccountSurfaces struct {
	Header BrandingSurface `json:"header,omitzero"`
	Main   BrandingSurface `json:"main,omitzero"`
}

// SignInColors are the sign-in page's: its main background, text and accent,
// and its primary button's background and text.
type SignInColors struct {
	Background string `json:"background,omitempty"`
	Text       string `json:"text,omitempty"`
	Accent     string `json:"accent,omitempty"`
	Button     string `json:"button,omitempty"`
	ButtonText string `json:"button_text,omitempty"`
}

// colorFields are the branding's colour keys by their path in the file.
func (b CheckoutBranding) colorFields() map[string]string {
	return map[string]string{
		"colors.accent": b.Colors.Accent, "colors.button": b.Colors.Button, "colors.button_text": b.Colors.ButtonText, "colors.control": b.Colors.Control, "colors.critical": b.Colors.Critical,
		"checkout.header.background": b.Checkout.Header.Background, "checkout.header.text": b.Checkout.Header.Text,
		"checkout.main.background": b.Checkout.Main.Background, "checkout.main.text": b.Checkout.Main.Text,
		"checkout.order_summary.background": b.Checkout.OrderSummary.Background, "checkout.order_summary.text": b.Checkout.OrderSummary.Text,
		"checkout.footer.background": b.Checkout.Footer.Background, "checkout.footer.text": b.Checkout.Footer.Text,
		"customer_accounts.header.background": b.CustomerAccounts.Header.Background, "customer_accounts.header.text": b.CustomerAccounts.Header.Text,
		"customer_accounts.main.background": b.CustomerAccounts.Main.Background, "customer_accounts.main.text": b.CustomerAccounts.Main.Text,
		"sign_in.background": b.SignIn.Background, "sign_in.text": b.SignIn.Text, "sign_in.accent": b.SignIn.Accent, "sign_in.button": b.SignIn.Button, "sign_in.button_text": b.SignIn.ButtonText,
	}
}

// LogoRef is the Branding logo, if one is set.
func (b CheckoutBranding) LogoRef() (refs.Ref, bool) {
	ref, ok := refs.ParseRef(rawValue(b.Logo))
	return ref, ok && ref.Kind == refs.KindImage
}

// FontFamilies are the font library families Branding's fonts name, sorted
// and each once: what a host loads for the checkout family and the account
// center. System families need no file.
func (b CheckoutBranding) FontFamilies() []string {
	var out []string
	for _, v := range []string{b.HeadingFont, b.BodyFont} {
		family, _, _, ok := fonts.ParseFontHandle(v)
		if _, system := fonts.SystemFont(family); ok && !system && !slices.Contains(out, family) {
			out = append(out, family)
		}
	}
	slices.Sort(out)
	return out
}

// CheckoutBlock is one content block on the checkout page: Shopify's
// Checkout Blocks "Static content" (a title, a description with basic
// formatting and inline links, a content type and Show collapsible): Heading
// (the title), Content (rich text, shown through SanitizeCheckoutHTML), Style
// (CheckoutBlockStyles) and Collapsible. Disabled hides a block, keeping it
// (the editor's eye).
type CheckoutBlock struct {
	Type        string `json:"type"`
	Heading     string `json:"heading,omitempty"`
	Content     string `json:"content,omitempty"`
	Style       string `json:"style,omitempty"`
	Collapsible bool   `json:"collapsible,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
}

// CheckoutBlockStyles are a static content block's content types, the ones
// Shopify's Static content block names (help.shopify.com Checkout Blocks
// "Static content"): plain text (the default), warning banner, border box
// and subdued box.
var CheckoutBlockStyles = []string{"plain_text", "warning_banner", "border_box", "subdued_box"}

// maxCheckoutContent caps a static content block's description (characters
// of the stored HTML).
const maxCheckoutContent = 2000

// shown is the block as the pages draw it: its description sanitized and a
// content type set. Collapsing needs a title to click, so a block without one
// shows open.
func (b CheckoutBlock) shown() CheckoutBlock {
	out := CheckoutBlock{Type: b.Type, Heading: b.Heading, Content: SanitizeCheckoutHTML(b.Content), Style: b.Style, Collapsible: b.Collapsible && b.Heading != ""}
	if out.Style == "" {
		out.Style = "plain_text"
	}
	return out
}

// CheckoutTargets are the places blocks go, named after the page and the
// section that hold them: every place Shopify's checkout and accounts editor
// takes blocks (shopify.dev UI extension targets
// purchase.checkout.block.render, placements INFORMATION, DELIVERY, PAYMENT
// and ORDER_SUMMARY; purchase.thank-you.block.render, ORDER_STATUS and
// ORDER_SUMMARY; customer-account.order-status.block.render). The checkout's
// Information (shown above the contact details), Shipping (under the
// shipping method), Payment (under the pay button) and Order summary (under
// the totals); the thank-you page's Order status (above the status) and
// Order summary (under the totals); the customer accounts Order status page
// (above the status). Each takes up to three blocks, Shopify's limit of app
// blocks per area.
var CheckoutTargets = []string{"checkout_information", "checkout_shipping", "checkout_payment", "checkout_order_summary", "thank_you_order_status", "thank_you_order_summary", "order_status"}

// EffectiveBlocks is the content the pages show by target: the complete
// blocks the file lists that are not hidden, in order, sanitized (shown), so
// the shells may draw Content as HTML.
func (l CheckoutLayout) EffectiveBlocks() map[string][]CheckoutBlock {
	out := map[string][]CheckoutBlock{}
	for target, blocks := range l.Blocks {
		list := []CheckoutBlock{}
		for _, b := range blocks {
			if b.Complete() && !b.Disabled {
				list = append(list, b.shown())
			}
		}
		out[target] = list
	}
	return out
}

var checkoutHex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (b CheckoutBranding) check() error {
	switch {
	case b.LogoPosition != "" && b.LogoPosition != "left" && b.LogoPosition != "center" && b.LogoPosition != "right":
		return errors.New("branding logo_position must be left, center or right")
	case b.FieldStyle != "" && b.FieldStyle != "outlined" && b.FieldStyle != "filled":
		return errors.New("branding field_style must be outlined or filled")
	}
	for name, v := range b.colorFields() {
		if v != "" && !checkoutHex.MatchString(v) {
			return fmt.Errorf("branding %s must be a #rrggbb colour or empty", name)
		}
	}
	for name, v := range map[string]string{"heading_font": b.HeadingFont, "body_font": b.BodyFont} {
		if _, _, _, handle := fonts.ParseFontHandle(v); v != "" && !handle {
			return fmt.Errorf("branding %s must be a font library handle (inter_n4)", name)
		}
	}
	if b.CornerRadius != nil && (*b.CornerRadius < 4 || *b.CornerRadius > 10) {
		return errors.New("branding corner_radius must be 4 to 10")
	}
	if b.LogoWidth != 0 && (b.LogoWidth < 40 || b.LogoWidth > 240) {
		return errors.New("branding logo_width must be 40 to 240")
	}
	if len(b.Logo) > 0 && string(b.Logo) != "null" {
		if _, ok := b.LogoRef(); !ok {
			return errors.New("branding logo must be an image reference")
		}
	}
	return nil
}

func (b CheckoutBlock) check() error {
	if b.Type != "static_content" {
		return fmt.Errorf("unknown block type %q (static_content)", b.Type)
	}
	for _, f := range []struct {
		name, v string
		max     int
	}{{"heading", b.Heading, 80}, {"content", b.Content, maxCheckoutContent}} {
		if utf8.RuneCountInString(f.v) > f.max {
			return fmt.Errorf("%s holds at most %d characters", f.name, f.max)
		}
	}
	if b.Style != "" && !slices.Contains(CheckoutBlockStyles, b.Style) {
		return fmt.Errorf("style must be one of %s", strings.Join(CheckoutBlockStyles, ", "))
	}
	return nil
}

// Complete reports whether a block has something to show: a title or
// description text. The editor saves blocks while the merchant fills them
// in; the page shows only complete ones.
func (b CheckoutBlock) Complete() bool {
	return b.Heading != "" || checkoutHTMLHasText(SanitizeCheckoutHTML(b.Content))
}

// externalOrigin is one exact https origin as CSP writes it: a lower-case
// host name and an optional port, nothing else.
var externalOrigin = regexp.MustCompile(`^https://[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+(:[0-9]{1,5})?$`)

const maxCheckoutBlocks = 3

func defaultCheckoutLayout() CheckoutLayout {
	return CheckoutLayout{ExternalOrigins: []string{}}
}

// ParseCheckoutLayout reads config/checkout.json strictly: unknown keys,
// wrong types and values over the contract's limits are errors.
func ParseCheckoutLayout(body []byte) (CheckoutLayout, error) {
	out := defaultCheckoutLayout()
	dec := json.NewDecoder(bytes.NewReader(themeproto.StripJSONComments(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return defaultCheckoutLayout(), fmt.Errorf("checkout layout: %w", err)
	}
	if dec.More() {
		return defaultCheckoutLayout(), errors.New("checkout layout: one JSON object expected")
	}
	if out.ExternalOrigins == nil {
		out.ExternalOrigins = []string{}
	}
	fail := func(format string, args ...any) (CheckoutLayout, error) {
		return defaultCheckoutLayout(), fmt.Errorf("checkout layout: "+format, args...)
	}
	if len(out.ExternalOrigins) > 10 {
		return fail("external_origins holds at most 10 entries")
	}
	if err := out.Branding.check(); err != nil {
		return fail("%v", err)
	}
	for target, blocks := range out.Blocks {
		if !slices.Contains(CheckoutTargets, target) {
			return fail("unknown block target %q (one of %s)", target, strings.Join(CheckoutTargets, ", "))
		}
		if len(blocks) > maxCheckoutBlocks {
			return fail("%s holds at most %d blocks", target, maxCheckoutBlocks)
		}
		for _, b := range blocks {
			if err := b.check(); err != nil {
				return fail("%s: %v", target, err)
			}
		}
	}
	seen := map[string]bool{}
	for _, origin := range out.ExternalOrigins {
		if !externalOrigin.MatchString(origin) || seen[origin] {
			return fail("external_origins entries are distinct https origins such as https://widget.example.com (lower case, no path or wildcard): %q", origin)
		}
		seen[origin] = true
	}
	return out, nil
}

// LoadCheckoutLayout returns the theme's layout, or the defaults when the
// file is missing. A file that does not parse also yields the defaults, with
// the reason, so the checkout page never fails because of the theme.
func LoadCheckoutLayout(ctx context.Context, reader themeproto.Reader) (CheckoutLayout, error) {
	body, err := reader.GetThemeFile(ctx, CheckoutLayoutPath)
	if errors.Is(err, themeproto.ErrThemeFileNotFound) {
		return defaultCheckoutLayout(), nil
	}
	if err != nil {
		return defaultCheckoutLayout(), err
	}
	return ParseCheckoutLayout(body)
}
