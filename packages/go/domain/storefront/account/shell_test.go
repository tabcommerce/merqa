package account

import (
	"bytes"
	"encoding/json"
	"html/template"
	"strings"
	"testing"

	"tabcommerce.io/domain/storefront/checkout"
	"tabcommerce.io/themeproto/settings"
)

func TestShellLinkColourAndStrings(t *testing.T) {
	// A yellow accent does not read on the white cards: links there are moved until they do; the accent itself still marks controls.
	css := string(Page{Brand: checkout.Brand{Accent: "#facc15", Surface: "#ffffff", Text: "#111111"}}.BrandCSS())
	if !strings.Contains(css, "--merqa-accent:#facc15") || strings.Contains(css, "--merqa-ac-section-link:#facc15") {
		t.Fatalf("brand css: %s", css)
	}

	got := Strings(map[string]string{"customer.login.title": "Connexion", "customer.account.greeting": "Bonjour, {{ name }}", "checkout.title": "Paiement"})
	if len(got) != 2 || got["login.title"] != "Connexion" || got["account.greeting"] != "Bonjour, {{ name }}" {
		t.Fatalf("strings: %v", got)
	}
	page := Page{Prefix: "/fr", Strings: got, Logo: &Logo{Src: "https://shop.test/logo.png", Width: 120}}
	if c := page.Config(false, nil); c.HomeURL != "/fr/" || c.Wishlist != "/fr/account/wishlist" || c.LogoutURL != "/fr/account/logout" || c.Preview || c.Logo == nil || c.Logo.Src != "https://shop.test/logo.png" {
		t.Fatalf("config: %+v", c)
	}
	if page.Label("login.title", "Sign in") != "Connexion" || page.Label("missing", "Fallback") != "Fallback" {
		t.Fatal("labels")
	}
}

func TestShellPreviewAndMenuLinks(t *testing.T) {
	menu := []settings.AccountLink{{Label: "Rewards", URL: "/pages/rewards/"}}
	c := Page{MenuLinks: menu}.Config(false, &Preview{AdminOrigin: "https://admin.test", Session: "s", Sequence: 3})
	if !c.Preview || c.Editor == nil || c.Editor.Sequence != 3 || len(c.Links) != 1 || c.Links[0].Label != "Rewards" {
		t.Fatalf("config: %+v", c)
	}
	if c := (Page{}).Config(false, nil); c.Links == nil || len(c.Links) != 0 {
		t.Fatalf("no menu: %+v", c.Links)
	}
	// A dark theme without Branding page colours keeps the account center's light page and white cards.
	dark := string(Page{Brand: checkout.Brand{Background: "#111111", Surface: "#1c1c1c", Text: "#f5f5f5", Accent: "#fafafa", AccentText: "#111111"}}.BrandCSS())
	for _, want := range []string{"--merqa-ac-main-bg:#fafafa", "--merqa-ac-section-bg:#ffffff", "--merqa-ac-header-bg:#ffffff", "--merqa-bg:#fafafa", "--merqa-surface:#ffffff"} {
		if !strings.Contains(dark, want) {
			t.Fatalf("dark theme %s: %s", want, dark)
		}
	}
	// Its light text does not read there, so the text is derived; its pale accent is made to read as a link.
	if strings.Contains(dark, "--merqa-ac-main-text:#f5f5f5") || strings.Contains(dark, "--merqa-ac-section-link:#fafafa") {
		t.Fatalf("dark theme text: %s", dark)
	}
}

// Checkout and accounts branding reaches the account center (accent, button,
// fonts, radius, the account pages' main background, which sign-in follows).
func TestShellBranding(t *testing.T) {
	seven := 7
	brand := checkout.Brand{Background: "#ffffff", Surface: "#f4f4f5", Text: "#111111", Accent: "#2b4c3f", AccentText: "#ffffff", Button: "#2b4c3f", ButtonText: "#ffffff", Radius: 8}.
		WithBranding(settings.CheckoutBranding{Colors: settings.BrandingColors{Accent: "#0b5cff"}, CustomerAccounts: settings.AccountSurfaces{Main: settings.BrandingSurface{Background: "#101010"}}, HeadingFont: "sans-serif_n4", CornerRadius: &seven}, nil)
	css := string(Page{Brand: brand}.BrandCSS())
	for _, want := range []string{"--merqa-accent:#0b5cff", "--merqa-button:#0b5cff", "--merqa-radius:7px", "--merqa-ac-main-bg:#101010", "--merqa-signin-bg:#101010"} {
		if !strings.Contains(css, want) {
			t.Fatalf("branding %s: %s", want, css)
		}
	}
}

// The header's logo aligns left (default), center or right (Branding logo_position).
func TestShellLogoAlignment(t *testing.T) {
	for pos, want := range map[string][2]bool{"": {false, false}, "left": {false, false}, "center": {true, false}, "right": {false, true}} {
		p := Page{Branding: settings.CheckoutBranding{LogoPosition: pos}}
		if got := [2]bool{p.LogoCenter(), p.LogoRight()}; got != want {
			t.Errorf("%q: center, right = %v, want %v", pos, got, want)
		}
	}
}

// One Branding styles the account center as fully as the checkout (as
// Shopify's): the header takes the customer accounts header colours, the page
// main's, cards the section colours derived from main, and every text is
// readable on the surface it sits on, explicit or derived.
func TestShellUsesTheWholeBranding(t *testing.T) {
	base := checkout.Brand{Background: "#ffffff", Surface: "#f4f4f5", Text: "#111111", Accent: "#2b4c3f", AccentText: "#ffffff", Radius: 8}
	branding := settings.CheckoutBranding{CustomerAccounts: settings.AccountSurfaces{Main: settings.BrandingSurface{Background: "#1c312b"}}, Checkout: settings.CheckoutSurfaces{Main: settings.BrandingSurface{Text: "#3b2f2f"}},
		Colors: settings.BrandingColors{Critical: "#b00020"}, FieldStyle: "filled", LogoPosition: "center"}
	page := Page{Brand: base.WithBranding(branding, nil), Branding: branding}
	css := string(page.BrandCSS())
	// The checkout's text does not read on the dark page: the page text is derived (light), cards a lighter step.
	for _, want := range []string{"--merqa-ac-main-bg:#1c312b", "--merqa-bg:#1c312b", "--merqa-error:#b00020", "--merqa-field-fill:4%"} {
		if !strings.Contains(css, want) {
			t.Errorf("want %s in %s", want, css)
		}
	}
	pal := page.Brand.Palette()
	if pal["ac-main"]["text"] == "#3b2f2f" || pal["ac-section"]["bg"] == "#ffffff" || pal["ac-header"]["bg"] != pal["ac-section"]["bg"] {
		t.Errorf("dark page surfaces: %v", pal)
	}
	if !page.LogoCenter() {
		t.Error("logo position is not applied")
	}
	// Per-surface keys: the header's own colours; an explicit text is honoured.
	own := settings.CheckoutBranding{CustomerAccounts: settings.AccountSurfaces{Header: settings.BrandingSurface{Background: "#222222", Text: "#ffcc00"}, Main: settings.BrandingSurface{Background: "#f6f5f1"}}}
	css = string(Page{Brand: base.WithBranding(own, nil), Branding: own}.BrandCSS())
	for _, want := range []string{"--merqa-ac-header-bg:#222222", "--merqa-ac-header-text:#ffcc00", "--merqa-ac-main-bg:#f6f5f1", "--merqa-ac-section-bg:#ffffff", "--merqa-ac-main-text:#111111"} {
		if !strings.Contains(css, want) {
			t.Errorf("own surfaces: want %s in %s", want, css)
		}
	}
}

// The customer accounts Order status page takes static content blocks, kept
// in config/checkout.json under order_status (checkout-layout.md "Blocks"):
// the page passes the sanitized blocks to the app; none is an empty list.
func TestShellPassesOrderStatusBlocks(t *testing.T) {
	layout, err := settings.ParseCheckoutLayout([]byte(`{"blocks":{"order_status":[{"type":"static_content","heading":"Returns","content":"<p>Free <a href=\"/pages/returns/\" onclick=\"x\">returns</a></p>"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	c := Page{OrderStatusBlocks: layout.EffectiveBlocks()["order_status"]}.Config(false, nil)
	if len(c.OrderStatusBlocks) != 1 || c.OrderStatusBlocks[0].Content != `<p>Free <a href="/pages/returns/">returns</a></p>` || c.OrderStatusBlocks[0].Style != "plain_text" {
		t.Fatalf("blocks = %+v", c.OrderStatusBlocks)
	}
	raw, _ := json.Marshal(Page{}.Config(false, nil))
	if !strings.Contains(string(raw), `"order_status_blocks":[]`) {
		t.Fatalf("no blocks = %s", raw)
	}
}

// The consent host carries the theme's consent words (escaped JSON) and the privacy policy for the platform controls.
func TestShellConsentHostCarriesThemeWords(t *testing.T) {
	words := ConsentWords(map[string]string{"consent.title": `Cookies "chez" <Atelier>`, "consent.accept": "Oui", "consent.dialog_title": "Vos choix", "consent.saved": "OK", "customer.login.title": "Connexion"})
	var got map[string]string
	if err := json.Unmarshal([]byte(words), &got); err != nil || len(got) != 2 || got["title"] != `Cookies "chez" <Atelier>` || got["accept"] != "Oui" {
		t.Fatalf("words: %s %v", words, err)
	}
	if ConsentWords(map[string]string{"customer.login.title": "Connexion"}) != "" {
		t.Fatal("a theme without consent words passes an empty set")
	}
	var out bytes.Buffer
	fields := map[string]any{"ConsentHead": template.HTML(`<meta name="merqa-consent" content="required">`), "ConsentWords": words,
		"Policies": []Policy{{Type: "refund", Title: "Retours", URL: "/eu/retours/"}, {Type: "privacy", Title: "Confidentialité", URL: "/eu/confidentialite/"}}}
	if err := Template.Execute(&out, fields); err != nil {
		t.Fatal(err)
	}
	host := out.String()[strings.Index(out.String(), "<div data-merqa-consent-controls"):]
	host = host[:strings.Index(host, ">")+1]
	if !strings.Contains(host, `data-privacy-url="/eu/confidentialite/"`) || !strings.Contains(host, `data-words="{&#34;accept&#34;:&#34;Oui&#34;`) || strings.Contains(host, "<Atelier>") {
		t.Fatalf("host: %s", host)
	}
}

func TestDownloadWords(t *testing.T) {
	p := Page{LocaleCode: "zh_CN", Strings: map[string]string{"downloads": "资源"}}
	got := p.Config(false, nil).Strings
	if got["downloads"] != "资源" || got["get_file"] != "下载" || got["downloads_sent"] == "" || len(p.Strings) != 1 {
		t.Fatal("missing or overwritten download words")
	}
}
