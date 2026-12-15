package checkout

import (
	"fmt"
	"html/template"
	"math"
	"regexp"
	"strconv"
	"strings"

	themefonts "tabcommerce.io/themeproto/fonts"
	"tabcommerce.io/themeproto/settings"
	themevalues "tabcommerce.io/themeproto/values"
)

// Brand is the theme's global brand settings, each checked to be a plain CSS
// value: anything else falls back to the starter theme's default.
type Brand struct {
	Background, Surface, Text, Accent, AccentText string
	// Button and ButtonText colour the primary button; they default to the accent.
	Button, ButtonText    string
	HeadingFont, BodyFont string
	Radius                int
	// Error colours error messages and invalid fields; FilledFields gives fields a light fill instead of the page colour.
	Error        string
	FilledFields bool
	// FontCSS carries @font-face rules for bundled theme fonts (BundledFontCSS)
	// and Branding's font library fonts (WithBrandingFonts).
	FontCSS template.CSS
	// FixedPanels: Branding named the form and order summary backgrounds, so
	// the page keeps them on their sides instead of choosing by lightness.
	FixedPanels bool
	// Branding is the Checkout and accounts branding (WithBrandingFonts):
	// what Palette derives every surface's colours from.
	Branding settings.CheckoutBranding
}

var (
	cssColor = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)
	cssFonts = regexp.MustCompile(`^[A-Za-z0-9 ,'"-]{1,200}$`)
)

// bundledFonts maps the starter's bundled families (by id: the handle's
// family with dashes, "instrument-sans") to stacks led by that family.
var bundledFonts = map[string]string{
	"barlow":          `"Barlow", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, Arial, sans-serif`,
	"geist":           `"Geist", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, Arial, sans-serif`,
	"inter":           `"Inter", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, Arial, sans-serif`,
	"instrument-sans": `"Instrument Sans", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, Arial, sans-serif`,
	"fraunces":        `"Fraunces", ui-serif, Georgia, "Times New Roman", serif`,
	"newsreader":      `"Newsreader", ui-serif, Georgia, "Times New Roman", serif`,
}

// defaultBrand is the Base checkout's own look: a neutral light page, white
// section cards, ink text and an ink accent on the system font. A store's
// theme brand replaces the accent, fonts and radius; the page keeps its own
// neutrals (checkout.css).
func defaultBrand() Brand {
	return Brand{Background: "#f6f5f2", Surface: "#ffffff", Text: "#1a1a1a", Accent: "#1a1a1a", AccentText: "#ffffff",
		HeadingFont: systemFont, BodyFont: systemFont, Radius: 8, Error: "#c62828"}
}

const systemFont = `-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif, "Apple Color Emoji", "Segoe UI Emoji"`

// CSS is the brand as CSS custom properties. Every value is checked again
// here, so only plain colors, font stacks and a bounded radius are written.
func (b Brand) CSS() template.CSS {
	d := defaultBrand()
	color := func(v, fallback string) string {
		if cssColor.MatchString(v) {
			return v
		}
		return fallback
	}
	font := func(v, fallback string) string {
		if cssFonts.MatchString(v) {
			return v
		}
		return fallback
	}
	radius := b.Radius
	if radius < 0 || radius > 48 {
		radius = d.Radius
	}
	accent, accentText := color(b.Accent, d.Accent), color(b.AccentText, d.AccentText)
	bg, surface := color(b.Background, d.Background), color(b.Surface, d.Surface)
	// The checkout puts its form on the lighter of the two (fields read best there) and the
	// order on the darker, whichever way round the theme uses them (page and cards).
	page, panel := bg, surface
	if lb, ok := luminance(bg); ok && !b.FixedPanels {
		if ls, ok := luminance(surface); ok && ls > lb {
			page, panel = surface, bg
		}
	}
	fill := 0 // Percent of text mixed into the field background (checkout.css --co-field).
	if b.FilledFields {
		fill = 4
	}
	return b.FontCSS + template.CSS(b.Palette().CSS()) + template.CSS(fmt.Sprintf(":root{--merqa-bg:%s;--merqa-surface:%s;--merqa-page:%s;--merqa-panel:%s;--merqa-text:%s;--merqa-accent:%s;--merqa-accent-text:%s;--merqa-button:%s;--merqa-button-text:%s;--merqa-font-heading:%s;--merqa-font-body:%s;--merqa-radius:%dpx;--merqa-error:%s;--merqa-field-fill:%d%%}",
		bg, surface, page, panel, color(b.Text, d.Text), accent, accentText,
		color(b.Button, accent), color(b.ButtonText, accentText),
		font(b.HeadingFont, d.HeadingFont), font(b.BodyFont, d.BodyFont), radius, color(b.Error, d.Error), fill))
}

// The protocol represents a color setting as a drop, while untyped
// settings and the shop's fallback accent are plain strings.
func settingColor(v any) string {
	if c, ok := v.(themevalues.Color); ok {
		v = c["hex"]
	}
	raw, _ := v.(string)
	if cssColor.MatchString(raw) {
		return raw
	}
	return ""
}

func BrandOf(settings map[string]interface{}) Brand {
	b := defaultBrand()
	color := func(id string, into *string) {
		if v := settingColor(settings[id]); v != "" {
			*into = v
		}
	}
	color("color_background", &b.Background)
	color("color_surface", &b.Surface)
	color("color_text", &b.Text)
	// Atelier 2 keeps page colors in color schemes; the first is the page default.
	if schemes, ok := settings["color_schemes"].([]interface{}); ok && len(schemes) > 0 {
		if first, ok := schemes[0].(map[string]interface{}); ok {
			if scheme, ok := first["settings"].(map[string]interface{}); ok {
				color := func(id string, into *string) {
					if v := settingColor(scheme[id]); v != "" {
						*into = v
					}
				}
				color("background", &b.Background)
				color("surface", &b.Surface)
				color("text", &b.Text)
			}
		}
	}
	// The primary button colours (Buttons › Primary button) are the brand accent.
	color("palette_primary_button_background", &b.Accent)
	color("palette_primary_button_text", &b.AccentText)
	// Shopify themes (Impact) set the checkout's accent and button colours themselves.
	color("checkout_accent_color", &b.Accent)
	color("checkout_button_color", &b.Button)
	if b.Button == "" {
		b.Button, b.ButtonText = b.Accent, b.AccentText
	} else {
		b.ButtonText = readableOn(b.Button)
	}
	// Typography › Fonts (font_picker handles).
	for id, into := range map[string]*string{"type_heading_font": &b.HeadingFont, "type_body_font": &b.BodyFont} {
		if stack, ok := themeFontStack(settings[id]); ok {
			*into = stack
		}
	}
	// Input fields › Corner radius.
	switch r := settings["inputs_border_radius"].(type) {
	case float64:
		if r >= 0 && r <= 48 {
			b.Radius = int(r)
		}
	case int:
		if r >= 0 && r <= 48 {
			b.Radius = r
		}
	}
	return b
}

// themeFontFamily is the family a font_picker setting names: a handle
// ("fraunces_n6") or the Font drop LoadSettings makes of it. bundled is the
// starter's bundled font id for that family ("instrument-sans"), if any.
func themeFontFamily(v interface{}) (family, fallback string, system bool, bundled string, ok bool) {
	switch f := v.(type) {
	case string:
		name, _, _, parsed := themefonts.ParseFontHandle(f)
		if !parsed {
			return "", "", false, "", false
		}
		if stack, sys := themefonts.SystemFontStack(name); sys {
			return stack, "", true, "", true
		}
		words := strings.Split(name, "_")
		for i, w := range words {
			if w != "" {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		family = strings.Join(words, " ")
	case themevalues.Font:
		family, _ = f["family"].(string)
		fallback, _ = f["fallback_families"].(string)
		if sys, _ := f["system"].(bool); sys {
			return family + ", " + fallback, "", true, "", family != ""
		}
	case map[string]interface{}:
		return themeFontFamily(themevalues.Font(f))
	default:
		return "", "", false, "", false
	}
	if family == "" {
		return "", "", false, "", false
	}
	id := strings.ReplaceAll(strings.ToLower(family), " ", "-")
	if _, ok := bundledFonts[id]; ok {
		bundled = id
	}
	return family, fallback, false, bundled, true
}

// themeFontStack is the CSS stack for a font_picker setting: the bundled
// family's stack, a system stack, or the library family before its fallbacks.
func themeFontStack(v interface{}) (string, bool) {
	family, fallback, system, bundled, ok := themeFontFamily(v)
	switch {
	case !ok:
		return "", false
	case system:
		return family, cssFonts.MatchString(family)
	case bundled != "":
		return bundledFonts[bundled], true
	}
	if fallback == "" {
		fallback = "sans-serif"
	}
	stack := `"` + family + `", ` + fallback
	return stack, cssFonts.MatchString(stack)
}

// themeFontIDs are the bundled font ids of a theme's heading and body fonts
// (its font_picker settings).
func themeFontIDs(settings map[string]interface{}) []string {
	var out []string
	for _, id := range []string{"type_heading_font", "type_body_font"} {
		if _, _, _, bundled, ok := themeFontFamily(settings[id]); ok && bundled != "" {
			out = append(out, bundled)
		}
	}
	return out
}

// BrandWith is BrandOf with the store's Brand primary colour (commerce-settings.md "Brand")
// standing in for the accent when the theme sets none; a theme accent always wins.
func BrandWith(settings map[string]interface{}, primary string) Brand {
	set := func(id string) bool { return settingColor(settings[id]) != "" }
	if cssColor.MatchString(primary) && !set("palette_primary_button_background") && !set("checkout_accent_color") {
		merged := make(map[string]interface{}, len(settings)+2)
		for k, v := range settings {
			merged[k] = v
		}
		merged["palette_primary_button_background"] = primary
		if !set("palette_primary_button_text") {
			merged["palette_primary_button_text"] = readableOn(primary)
		}
		settings = merged
	}
	return BrandOf(settings)
}

// BrandForTheme builds BrandWith and attaches @font-face rules for any bundled theme fonts.
func BrandForTheme(settings map[string]interface{}, primary string, assetURL func(string) string) Brand {
	b := BrandWith(settings, primary)
	b.FontCSS = BundledFontCSS(themeFontIDs(settings), assetURL)
	return b
}

// WithBranding applies a theme's Checkout and accounts branding
// (config/checkout.json "branding") over the brand its settings give: each
// set key replaces the theme's, text on a new accent or button is chosen for
// contrast, and a bundled Branding font brings its faces. The logo is the
// page's concern (it is an image reference). Fonts named by font library
// handle need the families: WithBrandingFonts.
func (b Brand) WithBranding(br settings.CheckoutBranding, assetURL func(string) string) Brand {
	return b.WithBrandingFonts(br, assetURL, nil)
}

// WithBrandingFonts is WithBranding with the font library families the
// branding's handles name (CheckoutBranding.FontFamilies, loaded by the
// host). A library font leads its stack and brings @font-face rules for its
// files (brandingFontCSS); a family the library did not give keeps the
// theme's font, unless the theme bundles it (the starter's fonts as handles,
// "fraunces_n4"); a system family is its stack.
func (b Brand) WithBrandingFonts(br settings.CheckoutBranding, assetURL func(string) string, fonts map[string]themefonts.FontFamily) Brand {
	hex := func(v string) bool { return v != "" && cssColor.MatchString(v) }
	b.Branding = br
	if hex(br.Checkout.Main.Background) {
		b.Background, b.FixedPanels = br.Checkout.Main.Background, true
	}
	if hex(br.Checkout.OrderSummary.Background) {
		b.Surface, b.FixedPanels = br.Checkout.OrderSummary.Background, true
	}
	if hex(br.Checkout.Main.Text) {
		b.Text = br.Checkout.Main.Text
	}
	if hex(br.Colors.Accent) {
		follows := b.Button == b.Accent && b.ButtonText == b.AccentText
		b.Accent, b.AccentText = br.Colors.Accent, readableOn(br.Colors.Accent)
		if follows {
			b.Button, b.ButtonText = b.Accent, b.AccentText
		}
	}
	if hex(br.Colors.Button) {
		b.Button, b.ButtonText = br.Colors.Button, readableOn(br.Colors.Button)
	}
	if hex(br.Colors.ButtonText) {
		b.ButtonText = br.Colors.ButtonText
	}
	if hex(br.Colors.Critical) {
		b.Error = br.Colors.Critical
	}
	b.FilledFields = br.FieldStyle == "filled"
	var faces []string
	var library []libraryFace
	for _, f := range []struct {
		id   string
		into *string
	}{{br.HeadingFont, &b.HeadingFont}, {br.BodyFont, &b.BodyFont}} {
		family, style, weight, ok := themefonts.ParseFontHandle(f.id)
		if !ok {
			continue
		}
		if stack, system := themefonts.SystemFontStack(family); system {
			*f.into = stack
			continue
		}
		if lib, ok := fonts[family]; ok && len(lib.Faces) > 0 {
			*f.into = `"` + libraryFontName(lib) + `", ` + libraryFallback(lib.Fallback)
			library = append(library, libraryFace{lib, style, weight})
			continue
		}
		// Not in the library: the theme's bundled family of that name, if any.
		id := strings.ReplaceAll(family, "_", "-")
		if stack, ok := bundledFonts[id]; ok {
			*f.into = stack
			if spec := bundledFontSpecs[id]; !strings.Contains(string(b.FontCSS), `font-family:"`+spec.family+`"`) {
				faces = append(faces, id)
			}
		}
	}
	if len(faces) > 0 {
		b.FontCSS += BundledFontCSS(faces, assetURL)
	}
	b.FontCSS += brandingFontCSS(library)
	if r := br.CornerRadius; r != nil && *r >= 0 && *r <= 48 {
		b.Radius = *r
	}
	return b
}

type bundledFontSpec struct {
	family  string
	weights string
	static  []int
}

var bundledFontSpecs = map[string]bundledFontSpec{
	"barlow":          {family: "Barlow", static: []int{400, 500, 600, 700}},
	"geist":           {family: "Geist", weights: "100 900"},
	"inter":           {family: "Inter", weights: "100 900"},
	"instrument-sans": {family: "Instrument Sans", weights: "400 700"},
	"fraunces":        {family: "Fraunces", weights: "100 900"},
	"newsreader":      {family: "Newsreader", weights: "200 800"},
}

const (
	unicodeRangeLatin    = "U+0000-00FF,U+0131,U+0152-0153,U+02BB-02BC,U+02C6,U+02DA,U+02DC,U+0304,U+0308,U+0329,U+2000-206F,U+20AC,U+2122,U+2191,U+2193,U+2212,U+2215,U+FEFF,U+FFFD"
	unicodeRangeLatinExt = "U+0100-02BA,U+02BD-02C5,U+02C7-02CC,U+02CE-02D7,U+02DD-02FF,U+0304,U+0308,U+0329,U+1D00-1DBF,U+1E00-1E9F,U+1EF2-1EFF,U+2020,U+20A0-20AB,U+20AD-20C0,U+2113,U+2C60-2C7F,U+A720-A7FF"
)

func safeFontAssetURL(raw string) bool {
	if raw == "" || strings.Contains(raw, "/missing/") {
		return false
	}
	if !strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") {
		return false
	}
	return !strings.ContainsAny(raw, "\"'\\()<>; \t\r\n")
}

// libraryFace is a library family Branding uses, in the style and weight its handle names.
type libraryFace struct {
	family themefonts.FontFamily
	style  string
	weight int
}

var (
	plainFontName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 -]{0,99}$`)
	plainUnicodeRange = regexp.MustCompile(`^[Uu]\+[0-9A-Fa-f?]{1,6}(-[0-9A-Fa-f]{1,6})?(, ?[Uu]\+[0-9A-Fa-f?]{1,6}(-[0-9A-Fa-f]{1,6})?)*$`)
	fontHost          = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)
)

// libraryFontName is the family name the brand style declares: the library's
// when it is plain words, else one made from the handle (always a CSS-safe
// name), so a family name never needs escaping.
func libraryFontName(f themefonts.FontFamily) string {
	if plainFontName.MatchString(f.Name) {
		return f.Name
	}
	return "merqa-font-" + strings.ReplaceAll(f.Handle, "_", "-")
}

// libraryFallback is the family's fallback stack when it is plain CSS, else sans-serif.
func libraryFallback(stack string) string {
	if stack != "" && cssFonts.MatchString(stack) && len(stack) <= 120 {
		return stack
	}
	return "sans-serif"
}

// safeLibraryFontURL: an https file on a plain host, or a same-origin path;
// nothing that could leave a quoted CSS url().
func safeLibraryFontURL(raw string) bool {
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "\"'\\()<>;{} \t\r\n") {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		return !strings.HasPrefix(raw, "//")
	}
	host, ok := strings.CutPrefix(raw, "https://")
	if !ok {
		return false
	}
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	return fontHost.MatchString(host)
}

// brandingWeights are the weights the checkout and account pages draw text in.
var brandingWeights = []int{400, 500, 600, 700}

// brandingFontCSS declares the files of the library families Branding uses:
// for each family and style, the faces nearest the chosen weight and the
// weights the pages draw (regular to bold), every subset; browsers fetch only
// the faces a page uses. Faces with an unsafe URL, format or range are left out.
func brandingFontCSS(used []libraryFace) template.CSS {
	type key struct{ family, style string }
	weights := map[key][]int{}
	var order []key
	families := map[string]themefonts.FontFamily{}
	for _, u := range used {
		k := key{u.family.Handle, u.style}
		if _, seen := weights[k]; !seen {
			order = append(order, k)
			weights[k] = append([]int{}, brandingWeights...)
		}
		weights[k] = append(weights[k], u.weight)
		families[u.family.Handle] = u.family
	}
	var out strings.Builder
	for _, k := range order {
		f := families[k.family]
		name := libraryFontName(f)
		chosen := map[int]bool{}
		for _, w := range weights[k] {
			if v, ok := nearestFace(f, k.style, w); ok {
				chosen[v] = true
			}
		}
		for _, face := range f.Faces {
			if face.Style != k.style || !chosen[face.Weight] || !safeLibraryFontURL(face.URL) || (face.Format != "woff2" && face.Format != "woff") {
				continue
			}
			ranges := ""
			if face.UnicodeRange != "" {
				if !plainUnicodeRange.MatchString(face.UnicodeRange) {
					continue
				}
				ranges = ";unicode-range:" + face.UnicodeRange
			}
			fmt.Fprintf(&out, `@font-face{font-family:"%s";font-style:%s;font-weight:%d;font-display:swap;src:url("%s") format("%s")%s}`,
				name, face.Style, face.Weight, face.URL, face.Format, ranges)
		}
	}
	return template.CSS(out.String())
}

// nearestFace is the weight of the family's face in style closest to weight.
func nearestFace(f themefonts.FontFamily, style string, weight int) (int, bool) {
	best, found := 0, false
	for _, face := range f.Faces {
		if face.Style != style || face.Weight < 100 || face.Weight > 900 {
			continue
		}
		if d, bd := abs(face.Weight-weight), abs(best-weight); !found || d < bd || d == bd && face.Weight > best {
			best, found = face.Weight, true
		}
	}
	return best, found
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// BundledFontCSS returns validated @font-face rules for bundled font ids (each once).
func BundledFontCSS(ids []string, assetURL func(string) string) template.CSS {
	if assetURL == nil {
		return ""
	}
	var out strings.Builder
	seen := map[string]bool{}
	writeFace := func(family, weight, file, unicodeRange string) {
		u := assetURL(file)
		if !safeFontAssetURL(u) {
			return
		}
		fmt.Fprintf(&out, `@font-face{font-family:"%s";font-style:normal;font-weight:%s;font-display:swap;src:url("%s") format("woff2");unicode-range:%s}`,
			family, weight, u, unicodeRange)
	}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		spec, ok := bundledFontSpecs[id]
		if !ok {
			continue
		}
		seen[id] = true
		if len(spec.static) > 0 {
			for _, w := range spec.static {
				ws := strconv.Itoa(w)
				writeFace(spec.family, ws, fmt.Sprintf("%s-%d-latin-ext.woff2", id, w), unicodeRangeLatinExt)
				writeFace(spec.family, ws, fmt.Sprintf("%s-%d-latin.woff2", id, w), unicodeRangeLatin)
			}
			continue
		}
		writeFace(spec.family, spec.weights, id+"-latin-ext.woff2", unicodeRangeLatinExt)
		writeFace(spec.family, spec.weights, id+"-latin.woff2", unicodeRangeLatin)
	}
	return template.CSS(out.String())
}

// luminance is a hex colour's WCAG relative luminance; ok is false for anything but #rgb/#rrggbb.
func luminance(color string) (float64, bool) {
	hex := strings.TrimPrefix(color, "#")
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	if len(hex) != 6 {
		return 0, false
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, false
	}
	channel := func(c uint64) float64 {
		x := float64(c) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(v>>16&0xff) + 0.7152*channel(v>>8&0xff) + 0.0722*channel(v&0xff), true
}

// readableOn is white or near-black text, whichever contrasts more with a hex colour (white otherwise).
func readableOn(bg string) string {
	l, ok := luminance(bg)
	if !ok {
		return "#ffffff"
	}
	if (1.05)/(l+0.05) >= (l+0.05)/(0.0111+0.05) {
		return "#ffffff"
	}
	return "#111111"
}
