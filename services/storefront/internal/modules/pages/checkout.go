package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"tabcommerce.io/domain/storefront/account"
	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/domain/storefront/checkout/wording"
	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/storeapi"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/client"
	themefonts "tabcommerce.io/themeproto/fonts"
	themerefs "tabcommerce.io/themeproto/refs"
	"tabcommerce.io/themeproto/settings"
)

// CheckoutPage is what the trusted checkout page needs (architecture §7.3).
// It is not rendered by the theme: the theme contributes only its brand
// settings, config/checkout.json and checkout.* translations, all as data.
type CheckoutPage struct {
	Cards       bool // Theme card layout within the trusted shell.
	ConsentHead string
	// ConsentWords is the theme's consent.* words for the platform consent controls (account.ConsentWords).
	ConsentWords  string
	Policies      []data.Policy
	PolicyRequest bool // read a single long document, without preparing a payment page
	PrivacyNotice template.HTML
	ShopName      string
	// Prefix is the market URL prefix ("" for the primary market's default
	// language); Market and LocaleCode select the same context on the API.
	Prefix, Market, LocaleCode string
	// Locale is the BCP 47 tag for the page (lang, Intl); Dir is ltr or rtl.
	Locale, Dir string
	Form        *storeapi.CheckoutForm
	Layout      settings.CheckoutLayout
	Brand       Brand
	// Strings contains the effective checkout and receipt messages in this language.
	Strings map[string]string
	// Pay, when set, makes the page the pay page of an existing order.
	Pay *PayPage
	// SignedIn: the page was requested with a customer session, so checkout does not offer "Sign in".
	// An ended session is dropped by the first Store API call, as on every page.
	SignedIn bool
	// Logo is the theme header's logo; nil shows the shop name.
	Logo *Logo
	// LogoCenter centres the logo in the header, LogoRight puts it at the end (branding logo_position).
	LogoCenter, LogoRight bool
	// Currency is the store's in this market (the editor preview's sample cart).
	Currency         string
	CurrencyDecimals int
	// Analytics loads the first-party runtime: live pages only, never previews
	// (packages/contracts/analytics.md "Always on").
	Analytics bool
	// Takeover is the theme's own checkout page (templates/checkout) rendered
	// in its layout with the payment element's head (checkout-takeover.md);
	// nil serves the platform page.
	Takeover []byte
	// ReceiptKey makes the page the thank-you page (the key is in its address).
	GoogleTagFrameURL string
	ReceiptKey        bool
	RecoveryID        string
}

// CheckoutTemplate is the template a theme ships to take the checkout page over.
const CheckoutTemplate = "checkout"

// CheckoutPolicyQuery addresses a version of one published policy at /checkout.
const CheckoutPolicyQuery = "checkout_policy"

// Logo is an image for the checkout header and its display box in pixels
// (checkout.Logo, sized by checkout.FitLogo, shared with merqa theme dev).
type Logo = checkout.Logo

const (
	logoMaxWidth  = checkout.LogoMaxWidth
	logoMaxHeight = checkout.LogoMaxHeight
)

func fitLogo(src string, width, natW, natH int) *Logo {
	return checkout.FitLogo(src, width, natW, natH)
}

// headerLogo is the reference and width of the theme's logo, if any: the
// theme setting (Logo and favicon, like Horizon's), at about the width its
// desktop height gives a wordmark (height × 10/3, 120 by default). The
// height is the header section's when it declares one (Base), else the
// theme setting's.
func headerLogo(ctx context.Context, reader themeproto.Reader) (*data.Ref, int) {
	global, err := settings.LoadSettings(ctx, reader)
	if err != nil {
		return nil, 0
	}
	ref, ok := themerefs.ParseRef(global["logo"])
	if !ok || ref.Kind != "image" {
		return nil, 0
	}
	height, ok := headerSectionLogoHeight(ctx, reader)
	if !ok {
		height = global["logo_height"]
	}
	width := 120
	switch h := height.(type) {
	case float64:
		if h >= 12 && h <= 100 {
			width = int(h*10/3 + 0.5)
		}
	case int:
		if h >= 12 && h <= 100 {
			width = (h*10 + 1) / 3
		}
	}
	return &data.Ref{Kind: ref.Kind, ID: ref.ID}, width
}

// headerSectionLogoHeight is the desktop logo height set on the header
// section (Base), its saved value or its schema default. ok is false when
// the header section declares no logo_height, as in themes that keep it in
// Theme settings.
func headerSectionLogoHeight(ctx context.Context, reader themeproto.Reader) (interface{}, bool) {
	body, err := reader.GetThemeFile(ctx, "sections/header-group.json")
	if err != nil {
		return nil, false
	}
	var group struct {
		Sections map[string]struct {
			Type     string                 `json:"type"`
			Settings map[string]interface{} `json:"settings"`
		} `json:"sections"`
		Order []string `json:"order"`
	}
	if json.Unmarshal(themeproto.StripJSONComments(body), &group) != nil {
		return nil, false
	}
	for _, id := range group.Order {
		section, found := group.Sections[id]
		if !found || section.Type != "header" {
			continue
		}
		// A trusted shell never starts a worker. If the public theme has
		// not rendered yet, use the saved height or the theme setting.
		schema, known := headerSchema(ctx, reader, false)
		if known && !schema.declared {
			return nil, false
		}
		if v, saved := section.Settings["logo_height"]; saved {
			if exists, _ := reader.ThemeFileExists(ctx, "sections/header.liquid"); exists {
				return v, true
			}
		}
		return schema.height, schema.declared
	}
	return nil, false
}

// PayPage is an existing order the shopper may pay for (storefront-api "Order
// payment"), or the email check before it (State verify_email).
type PayPage struct {
	PaymentPart      string                             `json:"payment_part,omitempty"`
	AmountDue        int64                              `json:"amount_due,omitempty"`
	Acknowledgements []storeapi.CheckoutAcknowledgement `json:"acknowledgements,omitempty"`
	Key              string                             `json:"key"`
	// State is pay or verify_email; Failed: the typed email did not match.
	State  string `json:"state"`
	Failed bool   `json:"failed,omitempty"`
	// Email is what the shopper typed to verify; it goes with the payment.
	Email          string                   `json:"email,omitempty"`
	Order          *storeapi.ReceivedOrder  `json:"order,omitempty"`
	PaymentMethods []storeapi.PaymentMethod `json:"payment_methods,omitempty"`
	// MollieMethods: Mollie's methods for this order's total, currency and billing country.
	MollieMethods []storeapi.MollieOffer `json:"mollie_methods,omitempty"`
}

// Brand is shared with the local trusted checkout preview.
type Brand = checkout.Brand

// brandForTheme resolves the theme's brand settings (including bundled @font-face rules when present)
// with the store Brand's primary colour as accent fallback.
func brandForTheme(ctx context.Context, reader themeproto.Reader, settings map[string]interface{}, shop data.Shop) Brand {
	primary := ""
	if shop.Brand != nil {
		primary = shop.Brand.Colors.Primary
	}
	return checkout.BrandForTheme(settings, primary, themeAssetURL(ctx, reader))
}

// brandingFonts loads the font library families Checkout and accounts
// Typography names (the theme pages' Fonts). A library that cannot load them
// leaves the theme's fonts; the page itself never fails for it.
func (s *Service) brandingFonts(ctx context.Context, storeID uuid.UUID, branding settings.CheckoutBranding) map[string]themefonts.FontFamily {
	families := branding.FontFamilies()
	if s.deps.Fonts == nil || len(families) == 0 {
		return nil
	}
	fonts, err := s.deps.Fonts(ctx, storeID, families)
	if err != nil {
		if s.deps.Logger != nil {
			s.deps.Logger.WarnContext(ctx, "font library unavailable for checkout branding", "error", err)
		}
		return nil
	}
	return fonts
}

func themeAssetURL(ctx context.Context, reader themeproto.Reader) func(string) string {
	if reader == nil {
		return nil
	}
	return func(name string) string {
		ok, err := reader.ThemeFileExists(ctx, "assets/"+name)
		if err != nil || !ok {
			return ""
		}
		return reader.AssetURL(ctx, name)
	}
}

// checkoutLogo is the theme header's logo, else the store's Brand logo (commerce-settings.md "Brand").
func checkoutLogo(header *data.Ref, width int, data *data.PageData) *Logo {
	for _, image := range data.Resources.Images {
		if header != nil && image.ID == header.ID && image.Src != "" {
			return fitLogo(image.Src, width, image.Width, image.Height)
		}
	}
	if b := data.Shop.Brand; b != nil && b.Logo != nil && b.Logo.Src != "" {
		return fitLogo(b.Logo.Src, 120, b.Logo.Width, b.Logo.Height)
	}
	return nil
}

// checkout selects the platform or theme page around the same Storefront API.
func (s *Service) checkout(ctx context.Context, req Request, loc located) (Result, error) {
	if req.Query.Has(CheckoutPolicyQuery) {
		// Resolve the shop again under the same market and language. Only its
		// current published policies are eligible, even on takeover themes.
		snap, err := s.deps.CatalogReader.Page(ctx, req.StoreID, loc.sel.Context(), data.PageDataRequest{Route: data.Route{Kind: "index", Page: 1}})
		if err != nil {
			return Result{}, fmt.Errorf("%w: checkout policy: %w", ErrUpstream, err)
		}
		code := loc.sel.Locale
		if code == "" {
			code = snap.Shop.Locale
		}
		page := &CheckoutPage{
			PolicyRequest: true, Policies: snap.Shop.Policies,
			Prefix: loc.sel.Prefix, Market: loc.sel.Market.ID, LocaleCode: loc.sel.Locale,
			Locale: strings.ReplaceAll(code, "_", "-"),
		}
		return Result{Status: 200, Private: true, Dynamic: true, Checkout: page}, nil
	}
	// The signed recurring consent flow only exists in the trusted platform shell.
	presentation := s.checkoutPresentation(ctx, req.Theme)
	takeover := presentation.Templates && !req.Query.Has("purchase_plan") && hasTemplate(ctx, req.Theme, CheckoutTemplate)
	var group errgroup.Group
	var page *CheckoutPage
	var data *data.PageData
	group.Go(func() (err error) {
		page, err = s.checkoutPage(ctx, req, loc, presentation)
		return err
	})
	if takeover {
		group.Go(func() (err error) {
			data, err = s.fetch(ctx, req, loc.sel.Context(), "", Route{Kind: "index", Page: 1}, true, []string{CheckoutTemplate}, nil)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return Result{}, err
	}
	if takeover {
		var err error
		if page.Takeover, err = s.checkoutTakeover(ctx, req, loc, page, data); err != nil {
			return Result{}, err
		}
	}
	return Result{Status: 200, Dynamic: true, Checkout: page}, nil
}

// checkoutTakeover renders the theme's templates/checkout in its layout with
// the globals every page has — no cart or customer data: the theme's script
// reads the checkout API — and the payment element's data, stylesheet and
// script added to content_for_header.
func (s *Service) checkoutTakeover(ctx context.Context, req Request, loc located, page *CheckoutPage, data *data.PageData) ([]byte, error) {
	r, globals, _ := s.render(ctx, req, loc, data, CheckoutTemplate)
	cfg := checkout.PaymentConfig{Market: page.Market, LocaleCode: page.LocaleCode, Locale: page.Locale, CartURL: page.Prefix + "/cart", Preview: req.Fresh, Strings: page.Strings}
	cfg.Form.PaymentMethods = []storeapi.PaymentMethod{}
	if page.Form != nil && page.Form.PaymentMethods != nil {
		cfg.Form.PaymentMethods = page.Form.PaymentMethods
	}
	head, err := checkout.PaymentHead(cfg)
	if err != nil {
		return nil, err
	}
	if req.HeaderContent != nil {
		head = req.HeaderContent(CheckoutTemplate) + head
	}
	r.Header = head + AnalyticsHead(req.AnalyticsScript)
	html, err := client.RenderPage(ctx, req.Theme, CheckoutTemplate, globals, r)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", CheckoutTemplate, err)
	}
	return html, nil
}

func (s *Service) checkoutPage(ctx context.Context, req Request, loc located, presentation settings.CheckoutPresentation) (*CheckoutPage, error) {
	// These reads share only the resolved market.
	var group errgroup.Group
	var page *CheckoutPage
	var form *storeapi.CheckoutForm
	group.Go(func() (err error) {
		page, err = s.checkoutShell(ctx, req, loc, presentation)
		return err
	})
	group.Go(func() error {
		var err error
		if form, err = s.deps.CheckoutForm(ctx, req.StoreID, loc.sel); err != nil {
			return fmt.Errorf("%w: checkout form: %w", ErrUpstream, err)
		}
		return nil
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	page.Form = form
	return page, nil
}

// brandingLogo is the Checkout and accounts branding logo at its width
// (default 120) when the theme sets one, else the theme header's logo.
func brandingLogo(ctx context.Context, reader themeproto.Reader, branding settings.CheckoutBranding) (*data.Ref, int) {
	if ref, ok := branding.LogoRef(); ok {
		width := branding.LogoWidth
		if width == 0 {
			width = 120
		}
		return &data.Ref{Kind: ref.Kind, ID: ref.ID}, width
	}
	return headerLogo(ctx, reader)
}

// loadCheckoutLayout is the theme's config/checkout.json, or the defaults
// (logged) when it does not read.
func (s *Service) loadCheckoutLayout(ctx context.Context, reader themeproto.Reader) settings.CheckoutLayout {
	layout, err := settings.LoadCheckoutLayout(ctx, reader)
	if err != nil && s.deps.Logger != nil {
		s.deps.Logger.WarnContext(ctx, "checkout layout unreadable; using defaults", "error", err)
	}
	return layout
}

func (s *Service) checkoutPresentation(ctx context.Context, reader themeproto.Reader) settings.CheckoutPresentation {
	presentation, err := settings.LoadCheckoutPresentation(ctx, reader)
	if err != nil && s.deps.Logger != nil {
		s.deps.Logger.WarnContext(ctx, "checkout selection unreadable; using platform checkout", "error", err)
	}
	return presentation
}

func (s *Service) checkoutShell(ctx context.Context, req Request, loc located, presentation settings.CheckoutPresentation) (*CheckoutPage, error) {
	layout := s.loadCheckoutLayout(ctx, req.Theme)
	branding := layout.Branding
	logo, logoWidth := brandingLogo(ctx, req.Theme, branding)
	var refs []data.Ref
	if logo != nil {
		refs = append(refs, *logo)
	}
	req.checkoutWords = true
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
	page := &CheckoutPage{Cards: presentation.Cards, ConsentHead: req.consentHead(loc), ConsentWords: account.ConsentWords(translations), Policies: footerPolicies(data.Shop.Policies, loc, translations), PrivacyNotice: data.Shop.CheckoutPrivacyNotice(), ShopName: data.Shop.Name, Prefix: loc.sel.Prefix, Market: loc.sel.Market.ID, LocaleCode: loc.sel.Locale,
		Locale: strings.ReplaceAll(code, "_", "-"), Dir: "ltr", Layout: layout, Brand: brandForTheme(ctx, req.Theme, global, data.Shop).WithBrandingFonts(branding, themeAssetURL(ctx, req.Theme), s.brandingFonts(ctx, req.StoreID, branding)), Logo: checkoutLogo(logo, logoWidth, data), LogoCenter: branding.LogoPosition == "center", LogoRight: branding.LogoPosition == "right", Strings: map[string]string{},
		Currency: data.Shop.Currency, CurrencyDecimals: data.Shop.CurrencyDecimals, SignedIn: req.Customer != ""}
	page.Analytics = req.AnalyticsScript != ""
	if dir, ok := languageDrop(code, nil)["dir"].(string); ok {
		page.Dir = dir
	}
	words, err := wording.Resolve(ctx, req.Theme, code, data.SourceLocale, data.CheckoutWords, data.SourceCheckoutWords)
	if err != nil {
		// A broken locale file must not take down the payment page.
		if s.deps.Logger != nil {
			s.deps.Logger.WarnContext(ctx, "checkout locale unreadable; using platform wording", "error", err)
		}
		words, err = wording.Resolve(ctx, nil, code, data.SourceLocale, data.CheckoutWords, data.SourceCheckoutWords)
		if err != nil {
			return nil, err
		}
	}
	for key, value := range words {
		if name, ok := strings.CutPrefix(key, "order_received."); ok {
			page.Strings["receipt_"+name] = value
		}
		if name, ok := strings.CutPrefix(key, "checkout."); ok {
			page.Strings[name] = value
		}
	}
	return page, nil
}
