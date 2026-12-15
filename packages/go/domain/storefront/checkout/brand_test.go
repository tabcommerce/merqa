package checkout

import (
	"reflect"
	"strings"
	"testing"

	themefonts "tabcommerce.io/themeproto/fonts"
	"tabcommerce.io/themeproto/settings"
	themevalues "tabcommerce.io/themeproto/values"
)

// The trusted checkout takes the first colour scheme, the primary button
// colours, the font_picker handles (a bundled family as a stack led by it)
// and the inputs radius.
func TestBrandOfReadsColorSchemesAndBundledFonts(t *testing.T) {
	v2 := BrandOf(map[string]interface{}{
		"color_schemes": []interface{}{
			map[string]interface{}{"id": "scheme-1", "settings": map[string]interface{}{"background": "#ffffff", "text": "#18181b", "surface": "#f4f4f5", "border": "#e4e4e7"}},
			map[string]interface{}{"id": "scheme-3", "settings": map[string]interface{}{"background": "#18181b", "text": "#fafafa"}},
		},
		"palette_primary_button_background": "#2b4c3f", "palette_primary_button_text": "#ffffff", "type_heading_font": "fraunces_n6", "type_body_font": "geist_n4", "inputs_border_radius": 4.0,
	})
	if v2.Background != "#ffffff" || v2.Text != "#18181b" || v2.Surface != "#f4f4f5" || v2.Accent != "#2b4c3f" || v2.Radius != 4 {
		t.Fatalf("2.0 colors: %+v", v2)
	}
	if !strings.HasPrefix(v2.BodyFont, `"Geist", `) || !strings.Contains(v2.BodyFont, "sans-serif") || !strings.HasPrefix(v2.HeadingFont, `"Fraunces", `) || !strings.Contains(v2.HeadingFont, "serif") {
		t.Fatalf("2.0 fonts: %q / %q", v2.HeadingFont, v2.BodyFont)
	}
	if css := string(v2.CSS()); !strings.Contains(css, `--merqa-font-body:"Geist", `) {
		t.Fatalf("font stack rejected by CSS output: %s", css)
	}

	flat := BrandOf(map[string]interface{}{"color_background": "#101820", "color_text": "#f5f0e6", "color_surface": "#1c2630"})
	if flat.Background != "#101820" || flat.Text != "#f5f0e6" || flat.Surface != "#1c2630" {
		t.Fatalf("theme colours without schemes: %+v", flat)
	}
	if empty := BrandOf(map[string]interface{}{"color_schemes": []interface{}{}}); empty.Background != defaultBrand().Background {
		t.Fatalf("no schemes and no colours keep the default: %+v", empty)
	}
	// The keys themes used before Horizon's groups are not read.
	old := BrandOf(map[string]interface{}{"color_accent": "#123456", "color_accent_text": "#000000", "font_heading": "fraunces", "font_body": "Georgia, serif", "corner_radius": 2.0})
	if d := defaultBrand(); old.Accent != d.Accent || old.AccentText != d.AccentText || old.HeadingFont != d.HeadingFont || old.BodyFont != d.BodyFont || old.Radius != d.Radius {
		t.Fatalf("removed keys read: %+v", old)
	}
}

// Shopify themes (Impact) carry checkout colours of their own: the accent for
// links, checkboxes and the chosen method, and a separate button colour.
func TestBrandOfReadsShopifyCheckoutColours(t *testing.T) {
	b := BrandOf(map[string]interface{}{"checkout_accent_color": "#f0c417", "checkout_button_color": "#1a1a1a"})
	if b.Accent != "#f0c417" || b.Button != "#1a1a1a" || b.ButtonText != "#ffffff" {
		t.Fatalf("shopify checkout colours: %+v", b)
	}
	css := string(b.CSS())
	if !strings.Contains(css, "--merqa-button:#1a1a1a") || !strings.Contains(css, "--merqa-button-text:#ffffff") || !strings.Contains(css, "--merqa-accent:#f0c417") {
		t.Fatalf("css %s", css)
	}
	// The primary button colours alone colour both.
	a := BrandOf(map[string]interface{}{"palette_primary_button_background": "#123456", "palette_primary_button_text": "#ffffff"})
	if a.Accent != "#123456" || a.Button != "#123456" || a.ButtonText != "#ffffff" {
		t.Fatalf("single accent: %+v", a)
	}
}

// A theme without an accent takes the store's Brand primary colour (commerce-settings.md "Brand"); a theme accent wins.
func TestBrandFallsBackToStoreBrand(t *testing.T) {
	if b := BrandWith(map[string]interface{}{}, "#123456"); b.Accent != "#123456" || b.AccentText != "#ffffff" || b.Button != "#123456" {
		t.Fatalf("store primary: %+v", b)
	}
	if b := BrandWith(map[string]interface{}{}, "#f0e68c"); b.AccentText != "#111111" {
		t.Fatalf("readable text on a light primary: %+v", b)
	}
	if b := BrandWith(map[string]interface{}{"palette_primary_button_background": "#abcdef", "palette_primary_button_text": "#000000"}, "#123456"); b.Accent != "#abcdef" || b.AccentText != "#000000" {
		t.Fatalf("theme accent overridden: %+v", b)
	}
	if b := BrandWith(map[string]interface{}{"checkout_accent_color": "#f0c417"}, "#123456"); b.Accent != "#f0c417" {
		t.Fatalf("checkout accent overridden: %+v", b)
	}
	if b := BrandWith(map[string]interface{}{}, "not-a-color"); b.Accent != defaultBrand().Accent {
		t.Fatalf("invalid primary used: %+v", b)
	}
}

// The form sits on the lighter of the theme's background and surface, the order column on the
// darker one, whichever way round the theme has them.
func TestBrandPutsTheFormOnTheLighterTone(t *testing.T) {
	for _, tc := range []struct{ bg, surface, page, panel string }{
		{"#fbfaf7", "#f1eee8", "#fbfaf7", "#f1eee8"}, // warm paper page, darker surface
		{"#f0f0f0", "#ffffff", "#ffffff", "#f0f0f0"}, // grey page, white cards
		{"#111111", "#1c1c1c", "#1c1c1c", "#111111"}, // dark theme
		{"#ffffff", "#ffffff", "#ffffff", "#ffffff"},
	} {
		css := string(Brand{Background: tc.bg, Surface: tc.surface, Text: "#222222", Accent: "#000000", AccentText: "#ffffff"}.CSS())
		if !strings.Contains(css, "--merqa-page:"+tc.page+";") || !strings.Contains(css, "--merqa-panel:"+tc.panel+";") {
			t.Errorf("bg %s surface %s: %s", tc.bg, tc.surface, css)
		}
	}
}

func TestBundledFontCSSEmitsSafeFaceRules(t *testing.T) {
	assets := map[string]string{
		"fraunces-latin.woff2":       "/assets/aaa/fraunces-latin.woff2",
		"fraunces-latin-ext.woff2":   "/assets/bbb/fraunces-latin-ext.woff2",
		"barlow-400-latin.woff2":     "/assets/c400/barlow-400-latin.woff2",
		"barlow-400-latin-ext.woff2": "/assets/c400e/barlow-400-latin-ext.woff2",
		"barlow-500-latin.woff2":     "/assets/c500/barlow-500-latin.woff2",
		"barlow-600-latin.woff2":     "/assets/c600/barlow-600-latin.woff2",
		"barlow-700-latin.woff2":     "/assets/c700/barlow-700-latin.woff2",
		"geist-latin.woff2":          `https://bad.test/a");}</style><script>`,
		"geist-latin-ext.woff2":      "/assets/missing/geist-latin-ext.woff2",
	}
	lookup := func(name string) string { return assets[name] }

	b := BrandForTheme(map[string]interface{}{"type_heading_font": "fraunces_n7", "type_body_font": "barlow_n4"}, "#224433", lookup)
	css := string(b.CSS())
	for _, want := range []string{
		`@font-face{font-family:"Fraunces";font-style:normal;font-weight:100 900;font-display:swap;src:url("/assets/aaa/fraunces-latin.woff2") format("woff2")`,
		`@font-face{font-family:"Barlow";font-style:normal;font-weight:400;font-display:swap;src:url("/assets/c400/barlow-400-latin.woff2") format("woff2")`,
		`--merqa-accent:#224433`,
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("missing %q in CSS:\n%s", want, css)
		}
	}
	if strings.Count(css, `font-family:"Fraunces"`) != 2 {
		t.Fatalf("expected latin + latin-ext faces for Fraunces, got:\n%s", css)
	}

	// Duplicate heading/body font only emits once.
	dup := string(BundledFontCSS([]string{"fraunces", "fraunces"}, lookup))
	if strings.Count(dup, `font-family:"Fraunces"`) != 2 {
		t.Fatalf("duplicate font emitted twice:\n%s", dup)
	}

	// Unsafe or missing URLs never reach @font-face.
	unsafe := string(BundledFontCSS([]string{"geist", "geist"}, lookup))
	if unsafe != "" {
		t.Fatalf("unsafe/missing font URLs must be rejected, got %q", unsafe)
	}
}

// Checkout and accounts branding (checkout-layout.md "branding") replaces what
// the theme's settings give, key by key; empty keys keep the theme's.
func TestBrandingOverridesThemeBrand(t *testing.T) {
	themeBrand := BrandForTheme(map[string]interface{}{"color_background": "#ffffff", "color_surface": "#f4f4f5", "color_text": "#18181b", "palette_primary_button_background": "#2b4c3f", "palette_primary_button_text": "#ffffff", "type_heading_font": "geist_n6", "inputs_border_radius": 8.0}, "", nil)
	if same := themeBrand.WithBranding(settings.CheckoutBranding{}, nil); !reflect.DeepEqual(same, themeBrand) {
		t.Fatalf("empty branding changed the brand: %+v", same)
	}
	six := 6
	b := themeBrand.WithBranding(settings.CheckoutBranding{
		Checkout: settings.CheckoutSurfaces{Main: settings.BrandingSurface{Background: "#f0efe9", Text: "#222222"}, OrderSummary: settings.BrandingSurface{Background: "#fafaf7"}},
		Colors:   settings.BrandingColors{Accent: "#f0c417"}, HeadingFont: "fraunces_n7", BodyFont: "sans-serif_n4", CornerRadius: &six,
	}, nil)
	if b.Background != "#f0efe9" || b.Surface != "#fafaf7" || b.Text != "#222222" || b.Radius != 6 {
		t.Fatalf("colours and radius: %+v", b)
	}
	// One accent colours the button too when the theme has no separate button; text on it stays readable.
	if b.Accent != "#f0c417" || b.Button != "#f0c417" || b.AccentText != "#111111" || b.ButtonText != "#111111" {
		t.Fatalf("accent: %+v", b)
	}
	if stack, _ := themefonts.SystemFontStack("sans-serif"); !strings.HasPrefix(b.HeadingFont, `"Fraunces", `) || b.BodyFont != stack {
		t.Fatalf("fonts: %q / %q", b.HeadingFont, b.BodyFont)
	}
	// The merchant chose which side is the order summary: the page does not swap them by lightness.
	if css := string(b.CSS()); !strings.Contains(css, "--merqa-page:#f0efe9") || !strings.Contains(css, "--merqa-panel:#fafaf7") {
		t.Fatalf("panels swapped: %s", css)
	}
	button := themeBrand.WithBranding(settings.CheckoutBranding{Colors: settings.BrandingColors{Button: "#111111"}}, nil)
	if button.Button != "#111111" || button.ButtonText != "#ffffff" || button.Accent != "#2b4c3f" {
		t.Fatalf("button: %+v", button)
	}
	// A Branding font names a bundled family: its faces come with it.
	faces := themeBrand.WithBranding(settings.CheckoutBranding{BodyFont: "inter_n4"}, func(name string) string { return "https://cdn.example.com/assets/" + name })
	if !strings.Contains(string(faces.FontCSS), `font-family:"Inter"`) {
		t.Fatalf("font faces: %s", faces.FontCSS)
	}
}

func TestBrandingErrorAndFieldStyle(t *testing.T) {
	plain := string(defaultBrand().CSS())
	if !strings.Contains(plain, "--merqa-error:#c62828") || !strings.Contains(plain, "--merqa-field-fill:0%") {
		t.Fatalf("defaults: %s", plain)
	}
	b := defaultBrand().WithBranding(settings.CheckoutBranding{Colors: settings.BrandingColors{Critical: "#b00020"}, FieldStyle: "filled"}, nil)
	css := string(b.CSS())
	if !strings.Contains(css, "--merqa-error:#b00020") || !strings.Contains(css, "--merqa-field-fill:4%") {
		t.Fatalf("branded: %s", css)
	}
	// A value that is not a plain colour never reaches the CSS.
	b.Error = "red;}body{display:none"
	if css := string(b.CSS()); strings.Contains(css, "display") || !strings.Contains(css, "--merqa-error:#c62828") {
		t.Fatalf("unsafe error colour: %s", css)
	}
}

// libraryFamily is a font library family as the hosts load it: latin and
// latin-ext files for each style and weight.
func libraryFamily(handle, name, fallback, base string, variants ...string) themefonts.FontFamily {
	f := themefonts.FontFamily{Handle: handle, Name: name, Fallback: fallback}
	for _, v := range variants {
		_, style, weight, _ := themefonts.ParseFontHandle("x_" + v)
		for _, subset := range []string{"latin", "latin-ext"} {
			f.Faces = append(f.Faces, themefonts.FontFace{Style: style, Weight: weight, Subset: subset, UnicodeRange: "U+0000-00FF", Format: "woff2",
				URL: base + "/" + handle + "-" + v + "-" + subset + ".woff2"})
		}
	}
	return f
}

// Branding fonts named by font library handle use that family: its name
// leads the stack and the nonce'd brand style declares its files.
func TestBrandingLibraryFonts(t *testing.T) {
	fonts := map[string]themefonts.FontFamily{
		"playfair_display": libraryFamily("playfair_display", "Playfair Display", "serif", "https://fonts.example.com/f", "n4", "n5", "n6", "n7", "n9", "i4"),
		"inter":            libraryFamily("inter", "Inter", "sans-serif", "/fonts", "n1", "n2", "n3", "n4", "n5", "n6", "n7", "n8", "n9"),
	}
	b := defaultBrand().WithBrandingFonts(settings.CheckoutBranding{HeadingFont: "playfair_display_n7", BodyFont: "inter_n4"}, nil, fonts)
	if b.HeadingFont != `"Playfair Display", serif` || b.BodyFont != `"Inter", sans-serif` {
		t.Fatalf("stacks: %q / %q", b.HeadingFont, b.BodyFont)
	}
	css := string(b.CSS())
	for _, want := range []string{
		`@font-face{font-family:"Playfair Display";font-style:normal;font-weight:700;font-display:swap;src:url("https://fonts.example.com/f/playfair_display-n7-latin.woff2") format("woff2");unicode-range:U+0000-00FF}`,
		`src:url("/fonts/inter-n4-latin-ext.woff2") format("woff2")`,
		`--merqa-font-heading:"Playfair Display", serif;`,
		`--merqa-font-body:"Inter", sans-serif;`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("missing %q in\n%s", want, css)
		}
	}
	// Only the chosen style, at the weights the pages draw (regular to bold)
	// and the chosen one: no thin, black or italic files for Inter.
	for _, unwanted := range []string{"inter-n1-", "inter-n9-", "playfair_display-n9-", "playfair_display-i4-"} {
		if strings.Contains(css, unwanted) {
			t.Errorf("%s declared:\n%s", unwanted, css)
		}
	}
	if n := strings.Count(css, "@font-face"); n != 16 {
		t.Errorf("%d faces, want 4 weights x 2 subsets x 2 families:\n%s", n, css)
	}
	// The same family for both declares its files once.
	same := string(defaultBrand().WithBrandingFonts(settings.CheckoutBranding{HeadingFont: "inter_n7", BodyFont: "inter_n4"}, nil, fonts).FontCSS)
	if n := strings.Count(same, "@font-face"); n != 8 {
		t.Errorf("same family: %d faces:\n%s", n, same)
	}
}

// Only https files and same-origin paths reach @font-face, inside a quoted
// url() they cannot leave; names and fallbacks that are not plain CSS do not
// reach the stack.
func TestBrandingLibraryFontsAreSafe(t *testing.T) {
	bad := []string{
		`javascript:alert(1)`, `http://fonts.example.com/a.woff2`, `//evil.example/a.woff2`, `/\evil.example/a.woff2`, `a.woff2`,
		`https://fonts.example.com/a.woff2");}body{display:none}`, "https://fonts.example.com/a b.woff2", `https://user@fonts.example.com/a.woff2`, `https:///a.woff2`,
		`data:font/woff2;base64,AAAA`,
	}
	family := themefonts.FontFamily{Handle: "brand", Name: `Brand"};body{x:y`, Fallback: `serif;}body{display:none`}
	for _, u := range bad {
		family.Faces = append(family.Faces, themefonts.FontFace{Style: "normal", Weight: 400, URL: u, Format: "woff2"})
	}
	family.Faces = append(family.Faces,
		themefonts.FontFace{Style: "normal", Weight: 400, URL: "https://fonts.example.com/ok.woff2", Format: "truetype"},
		themefonts.FontFace{Style: "normal", Weight: 400, URL: "https://fonts.example.com/ok.woff2", Format: "woff2", UnicodeRange: "U+0000;}body{x:y"},
		themefonts.FontFace{Style: "normal", Weight: 400, URL: "https://fonts.example.com/good.woff", Format: "woff", UnicodeRange: "U+0000-00FF, U+0131"},
	)
	b := defaultBrand().WithBrandingFonts(settings.CheckoutBranding{BodyFont: "brand_n4"}, nil, map[string]themefonts.FontFamily{"brand": family})
	css := string(b.CSS())
	if n := strings.Count(css, "@font-face"); n != 1 || !strings.Contains(css, `src:url("https://fonts.example.com/good.woff") format("woff");unicode-range:U+0000-00FF, U+0131}`) {
		t.Fatalf("faces:\n%s", css)
	}
	for _, unwanted := range []string{"body{", "javascript", "evil", "display:none", "x:y"} {
		if strings.Contains(css, unwanted) {
			t.Errorf("%q reached the CSS:\n%s", unwanted, css)
		}
	}
	if b.BodyFont != `"merqa-font-brand", sans-serif` || !strings.Contains(css, `font-family:"merqa-font-brand"`) {
		t.Errorf("unsafe name: stack %q\n%s", b.BodyFont, css)
	}
}

// A handle the library cannot load keeps the theme's font, unless the family
// is one the theme bundles (the starter's fonts, expressed as handles): then
// the bundled stack and files apply. System handles need no file.
func TestBrandingFontHandleFallbacks(t *testing.T) {
	themeBrand := BrandOf(map[string]interface{}{"type_heading_font": "geist_n6", "type_body_font": "geist_n4"})
	if b := themeBrand.WithBrandingFonts(settings.CheckoutBranding{HeadingFont: "lobster_n4"}, nil, nil); b.HeadingFont != themeBrand.HeadingFont || b.FontCSS != "" {
		t.Errorf("missing family: %+v", b)
	}
	assets := func(name string) string { return "/assets/" + name }
	b := themeBrand.WithBrandingFonts(settings.CheckoutBranding{HeadingFont: "fraunces_n7", BodyFont: "instrument_sans_n4"}, assets, nil)
	if !strings.HasPrefix(b.HeadingFont, `"Fraunces", `) || !strings.HasPrefix(b.BodyFont, `"Instrument Sans", `) {
		t.Errorf("bundled stacks: %q / %q", b.HeadingFont, b.BodyFont)
	}
	if css := string(b.FontCSS); !strings.Contains(css, `url("/assets/fraunces-latin.woff2")`) || !strings.Contains(css, `url("/assets/instrument-sans-latin.woff2")`) {
		t.Errorf("bundled faces: %s", css)
	}
	sys := themeBrand.WithBrandingFonts(settings.CheckoutBranding{HeadingFont: "serif_n7", BodyFont: "sans-serif_n4"}, nil, nil)
	if !strings.HasPrefix(sys.HeadingFont, "ui-serif, ") || !strings.HasPrefix(sys.BodyFont, "system-ui, ") || sys.FontCSS != "" {
		t.Errorf("system: %q / %q / %q", sys.HeadingFont, sys.BodyFont, sys.FontCSS)
	}
	if css := string(sys.CSS()); !strings.Contains(css, "--merqa-font-heading:ui-serif, ") {
		t.Errorf("system stack did not reach the page: %s", css)
	}
	// The library's own family wins over the bundled one.
	lib := themeBrand.WithBrandingFonts(settings.CheckoutBranding{BodyFont: "inter_n4"}, assets, map[string]themefonts.FontFamily{"inter": libraryFamily("inter", "Inter", "sans-serif", "https://fonts.example.com", "n4")})
	if css := string(lib.FontCSS); !strings.Contains(css, "https://fonts.example.com/inter-n4-latin.woff2") || strings.Contains(css, "/assets/") {
		t.Errorf("library vs bundled: %s", css)
	}
}

// Themes whose settings follow Horizon's groups name the brand with the
// primary button colours, font_picker handles (or the Font drops LoadSettings
// makes of them) and the inputs radius.
func TestBrandReadsHorizonGroupedSettings(t *testing.T) {
	b := BrandForTheme(map[string]interface{}{
		"palette_primary_button_background": "#c8102e",
		"palette_primary_button_text":       "#ffffff",
		"type_heading_font":                 "fraunces_n6",
		"type_body_font":                    themevalues.Font{"family": "Instrument Sans", "fallback_families": "sans-serif", "style": "normal", "weight": 400},
		"inputs_border_radius":              float64(12),
	}, "#00ff00", func(name string) string { return "/assets/" + name })
	if b.Accent != "#c8102e" || b.AccentText != "#ffffff" || b.Button != "#c8102e" {
		t.Errorf("accent %s on %s, button %s: want the primary button colours", b.AccentText, b.Accent, b.Button)
	}
	if b.HeadingFont != bundledFonts["fraunces"] || b.BodyFont != bundledFonts["instrument-sans"] {
		t.Errorf("fonts %q / %q: want the bundled Fraunces and Instrument Sans stacks", b.HeadingFont, b.BodyFont)
	}
	if b.Radius != 12 {
		t.Errorf("radius %d, want inputs_border_radius 12", b.Radius)
	}
	for _, file := range []string{"/assets/fraunces-latin.woff2", "/assets/instrument-sans-latin.woff2"} {
		if !strings.Contains(string(b.FontCSS), file) {
			t.Errorf("font CSS lacks %s", file)
		}
	}

	library := BrandOf(map[string]interface{}{"type_heading_font": "playfair_display_n7", "type_body_font": "sans-serif_n4"})
	if library.HeadingFont != `"Playfair Display", sans-serif` {
		t.Errorf("library heading font %q", library.HeadingFont)
	}
	if !strings.HasPrefix(library.BodyFont, "system-ui") {
		t.Errorf("system body font %q", library.BodyFont)
	}

	if brand := BrandWith(map[string]interface{}{"palette_primary_button_background": "#123456"}, "#00ff00"); brand.Accent != "#123456" {
		t.Errorf("a theme primary button colour should win over the store brand: %s", brand.Accent)
	}
}
