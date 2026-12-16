package checkout

import (
	"strings"
	"testing"

	"tabcommerce.io/themeproto/settings"
)

func mustColor(t *testing.T, s string) rgb {
	t.Helper()
	c, ok := parseColor(s)
	if !ok {
		t.Fatalf("not a colour: %q", s)
	}
	return c
}

// Every text a surface draws reads on it: text, secondary and subdued text,
// links and status colours at 4.5:1, placeholders and field text on the
// field, button text on the button, and secondary text also on the
// surface's fills and tints.
func assertReadable(t *testing.T, name string, pal SurfacePalette) {
	t.Helper()
	for _, s := range Surfaces {
		c := pal[s]
		bg := mustColor(t, c["bg"])
		for _, role := range []string{"text", "text-2", "subdued", "link", "critical", "success", "info", "warning"} {
			if r := ratio(mustColor(t, c[role]), bg); r < 4.5 {
				t.Errorf("%s %s %s %s on %s: %.2f:1", name, s, role, c[role], c["bg"], r)
			}
		}
		fill := mustColor(t, c["fill-2"])
		for _, role := range []string{"text", "text-2", "subdued"} {
			if r := ratio(mustColor(t, c[role]), fill); r < 4.5 {
				t.Errorf("%s %s %s on its fill %s: %.2f:1", name, s, role, fill, r)
			}
		}
		field := mustColor(t, c["field"])
		for _, role := range []string{"field-text", "placeholder"} {
			if r := ratio(mustColor(t, c[role]), field); r < 4.5 {
				t.Errorf("%s %s %s on the field %s: %.2f:1", name, s, role, c["field"], r)
			}
		}
		if r := ratio(mustColor(t, c["button-text"]), mustColor(t, c["button"])); r < 4.5 {
			t.Errorf("%s %s button text %s on %s: %.2f:1", name, s, c["button-text"], c["button"], r)
		}
		if r := ratio(mustColor(t, c["accent"]), bg); r < 3 {
			t.Errorf("%s %s accent %s on %s: %.2f:1", name, s, c["accent"], c["bg"], r)
		}
	}
}

// The owner's settings (a dark page, a light grey summary, text left empty):
// every surface derives its own text:
// light on the page, dark on the summary, so nothing carries the page's text
// onto the summary.
func TestPaletteDerivesTextPerSurface(t *testing.T) {
	owner := settings.CheckoutBranding{
		Checkout:         settings.CheckoutSurfaces{Main: settings.BrandingSurface{Background: "#3D2525"}, OrderSummary: settings.BrandingSurface{Background: "#CDCACA"}},
		CustomerAccounts: settings.AccountSurfaces{Main: settings.BrandingSurface{Background: "#3D2525"}},
		Colors:           settings.BrandingColors{Accent: "#CA7F7F", Button: "#CDB1B1"},
	}
	pal := BrandOf(nil).WithBranding(owner, nil).Palette()
	want := map[string]string{"main": "#3d2525", "summary": "#cdcaca", "header": "#3d2525", "footer": "#3d2525", "ac-main": "#3d2525", "signin": "#3d2525"}
	for s, bg := range want {
		if pal[s]["bg"] != bg {
			t.Errorf("%s background %s, want %s", s, pal[s]["bg"], bg)
		}
	}
	main, summary := mustColor(t, pal["main"]["text"]), mustColor(t, pal["summary"]["text"])
	if main.luminance() < 0.5 || summary.luminance() > 0.2 {
		t.Errorf("main text %s, summary text %s: want light on the page and dark on the summary", main, summary)
	}
	// The account cards and header are a step off the dark page, not white.
	if pal["ac-section"]["bg"] == "#ffffff" || pal["ac-header"]["bg"] == "#ffffff" {
		t.Errorf("account surfaces ignore the branding: %v / %v", pal["ac-section"]["bg"], pal["ac-header"]["bg"])
	}
	if pal["main"]["button"] != "#cdb1b1" {
		t.Errorf("button %s", pal["main"]["button"])
	}
	assertReadable(t, "owner", pal)
}

// Readability holds for every palette: the default, light, middle and dark
// pages, odd accents and buttons, filled and coloured fields.
func TestPaletteIsReadableEverywhere(t *testing.T) {
	cases := map[string]settings.CheckoutBranding{
		"default": {},
		"mid":     {Checkout: settings.CheckoutSurfaces{Main: settings.BrandingSurface{Background: "#8A7F7F"}, Header: settings.BrandingSurface{Background: "#2F2A2A"}, Footer: settings.BrandingSurface{Background: "#6E6464"}}, CustomerAccounts: settings.AccountSurfaces{Main: settings.BrandingSurface{Background: "#8A7F7F"}}},
		"grey":    {Checkout: settings.CheckoutSurfaces{Main: settings.BrandingSurface{Background: "#777777"}, OrderSummary: settings.BrandingSurface{Background: "#888888"}}, CustomerAccounts: settings.AccountSurfaces{Main: settings.BrandingSurface{Background: "#777777"}}, Colors: settings.BrandingColors{Accent: "#777777", Button: "#808080"}},
		"yellow":  {Colors: settings.BrandingColors{Accent: "#facc15", Button: "#fde047"}, FieldStyle: "filled"},
		"navy":    {Checkout: settings.CheckoutSurfaces{Main: settings.BrandingSurface{Background: "#0b1f3a"}}, CustomerAccounts: settings.AccountSurfaces{Main: settings.BrandingSurface{Background: "#0b1f3a"}}, Colors: settings.BrandingColors{Control: "#ffffff", Critical: "#ff0000"}},
		"signin":  {SignIn: settings.SignInColors{Background: "#0f766e", Accent: "#0f766e", Button: "#ffffff"}},
	}
	for name, br := range cases {
		assertReadable(t, name, BrandOf(nil).WithBranding(br, nil).Palette())
	}
}

// An explicit text colour is honoured even where it does not read (the
// merchant chose it); an empty one is derived, and an inherited one is
// used only where it reads.
func TestPaletteHonoursExplicitText(t *testing.T) {
	br := settings.CheckoutBranding{Checkout: settings.CheckoutSurfaces{
		Main:         settings.BrandingSurface{Background: "#ffffff", Text: "#555555"},
		OrderSummary: settings.BrandingSurface{Background: "#111111"},
	}}
	pal := BrandOf(nil).WithBranding(br, nil).Palette()
	if pal["main"]["text"] != "#555555" {
		t.Errorf("explicit main text %s", pal["main"]["text"])
	}
	if s := mustColor(t, pal["summary"]["text"]); ratio(s, mustColor(t, "#111111")) < 7 {
		t.Errorf("summary text %s is not derived for its dark background", s)
	}
	// The header follows main's background and main's text, which reads there.
	if pal["header"]["bg"] != "#ffffff" || pal["header"]["text"] != "#555555" {
		t.Errorf("header %v", pal["header"])
	}
}

// The default palette keeps the checkout's look: the form on the theme's
// lighter tone, the summary softened toward it, white account cards and header.
func TestPaletteDefaults(t *testing.T) {
	pal := BrandOf(nil).Palette()
	if pal["main"]["bg"] != "#ffffff" || pal["summary"]["bg"] != mix(mustColor(t, "#ffffff"), mustColor(t, "#f6f5f2"), 0.52).String() {
		t.Errorf("checkout tones: %s / %s", pal["main"]["bg"], pal["summary"]["bg"])
	}
	if pal["ac-main"]["bg"] != "#fafafa" || pal["ac-section"]["bg"] != "#ffffff" || pal["ac-header"]["bg"] != "#ffffff" || pal["signin"]["bg"] != "#ffffff" {
		t.Errorf("account tones: %v", pal)
	}
	css := BrandOf(nil).CSS()
	for _, want := range []string{"--merqa-main-bg:#ffffff;", "--merqa-summary-text:", "--merqa-ac-section-bg:#ffffff;", "--merqa-signin-button-text:", "--merqa-footer-pad:0px"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("want %s in %s", want, css)
		}
	}
}

// Contrast selection: readable picks the stronger of white and black and
// tints it toward the background only while it keeps 7:1; ensure moves a
// colour just far enough; soften stops before 4.6:1.
func TestContrastSelection(t *testing.T) {
	for _, bg := range []string{"#ffffff", "#000000", "#3d2525", "#8a7f7f", "#777777", "#cdcaca", "#facc15", "#0b5cff"} {
		b := mustColor(t, bg)
		r := readable(b)
		if ratio(r, b) < 4.5 {
			t.Errorf("readable on %s: %s %.2f:1", bg, r, ratio(r, b))
		}
		if e := extreme(b); ratio(r, b) < 7 && r != e {
			t.Errorf("readable on %s tinted below 7:1: %s", bg, r)
		}
		for _, c := range []string{"#ca7f7f", "#facc15", "#15803d", "#ffffff", "#000000"} {
			if got := ensure(mustColor(t, c), b, 4.5); ratio(got, b) < 4.5 {
				t.Errorf("ensure %s on %s: %s %.2f:1", c, bg, got, ratio(got, b))
			}
		}
		if s := soften(r, b, 0.45); ratio(s, b) < textContrast {
			t.Errorf("soften on %s: %s %.2f:1", bg, s, ratio(s, b))
		}
	}
	if got := ensure(mustColor(t, "#1d4ed8"), mustColor(t, "#ffffff"), 4.5); got.String() != "#1d4ed8" {
		t.Errorf("a colour that reads stays: %s", got)
	}
	if readable(mustColor(t, "#3d2525")).luminance() < 0.7 || readable(mustColor(t, "#cdcaca")).luminance() > 0.05 {
		t.Error("readable picks the wrong side")
	}
}

func TestCheckoutBordersMatchAcrossRelatedSurfaces(t *testing.T) {
	brand := BrandOf(nil)
	pal := brand.Palette()
	for _, surface := range []string{"summary", "header", "footer"} {
		for _, role := range []string{"border", "field-border"} {
			if pal[surface][role] != pal["main"][role] {
				t.Errorf("%s %s = %s, main = %s", surface, role, pal[surface][role], pal["main"][role])
			}
		}
	}
	brand.Branding.Checkout.OrderSummary.Background = "#111111"
	dark := brand.Palette()
	for _, role := range []string{"border", "field-border"} {
		if dark["summary"][role] == dark["main"][role] {
			t.Errorf("an independently branded dark summary must keep its own %s", role)
		}
	}
}
