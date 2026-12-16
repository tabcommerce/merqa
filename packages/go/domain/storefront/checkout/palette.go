package checkout

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"tabcommerce.io/themeproto/settings"
)

// The per-surface colours of the checkout family, the customer account pages
// and sign-in (checkout-layout.md "Branding", customer-account-pages.md):
// each surface has a background and a text colour, set in Checkout and
// accounts branding or followed and derived, and every other colour on it
// (subdued text, borders, fills, fields, links, status colours, button text)
// is derived from that pair so it reads there. The shells draw only these
// colours: nothing on a surface is a fixed neutral.

// Surfaces are the surfaces the brand writes colours for, as their CSS names
// (--merqa-<surface>-<role>).
var Surfaces = []string{"main", "header", "summary", "footer", "ac-header", "ac-main", "ac-section", "signin"}

// SurfaceRoles are the colours each surface gets, as their CSS names.
var SurfaceRoles = []string{"bg", "text", "text-2", "subdued", "border", "border-strong", "fill", "field", "field-text", "field-border", "placeholder",
	"fill-2", "link", "accent", "accent-text", "critical", "success", "info", "warning", "button", "button-text", "blend"}

// Minimum contrast of derived text (WCAG AA 4.5:1 for body text, with a
// margin), of status colours (they also sit on their own light tints) and
// of the accent where it marks controls (WCAG 1.4.11 3:1).
// Fills and selected rows on a surface mix at most fillShare of the text or
// the accent into its background, status tints tintShare of their colour
// (checkout.css, styles.css): derived text is checked on those too.
const (
	fillShare = 0.08
	tintShare = 0.12
)

const (
	textContrast   = 4.6
	statusContrast = 5.0
	uiContrast     = 3.0
)

// The account pages' page colour when Branding sets none (theme page colours
// do not reach them) and the default status hues, made readable per surface.
const (
	accountCanvas = "#fafafa"
	successHue    = "#15803d"
	infoHue       = "#1d4ed8"
	warningHue    = "#b45309"
)

type rgb struct{ r, g, b float64 }

var (
	white = rgb{255, 255, 255}
	black = rgb{0, 0, 0}
)

func parseColor(s string) (rgb, bool) {
	hex, ok := strings.CutPrefix(s, "#")
	if !ok {
		return rgb{}, false
	}
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	if len(hex) != 6 {
		return rgb{}, false
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return rgb{}, false
	}
	return rgb{float64(v >> 16 & 0xff), float64(v >> 8 & 0xff), float64(v & 0xff)}, true
}

func (c rgb) round() rgb { return rgb{math.Round(c.r), math.Round(c.g), math.Round(c.b)} }

func (c rgb) String() string {
	c = c.round()
	return fmt.Sprintf("#%02x%02x%02x", int(c.r), int(c.g), int(c.b))
}

// mix is t of b over a in sRGB (CSS color-mix(in srgb, b t, a)), rounded to a hex colour.
func mix(a, b rgb, t float64) rgb {
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}.round()
}

func (c rgb) luminance() float64 {
	ch := func(v float64) float64 {
		x := v / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.r) + 0.7152*ch(c.g) + 0.0722*ch(c.b)
}

// ratio is the WCAG contrast ratio of two colours.
func ratio(a, b rgb) float64 {
	la, lb := a.luminance(), b.luminance()
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// extreme is white or black, whichever contrasts more with bg (at least 4.58:1 on any colour).
func extreme(bg rgb) rgb {
	if ratio(black, bg) > ratio(white, bg) {
		return black
	}
	return white
}

// readable is the text derived for a background: white or black, whichever
// contrasts more, tinted toward the background as far as it keeps 7:1 (at
// most 12%), so text on a warm page is a warm off-white or near-black.
func readable(bg rgb) rgb {
	base := extreme(bg)
	best := base
	for t := 0.01; t <= 0.121; t += 0.01 {
		c := mix(base, bg, t)
		if ratio(c, bg) < 7 {
			break
		}
		best = c
	}
	return best
}

// ensure is c when it reads at min on bg, else c moved toward white or black
// just far enough that it does.
func ensure(c, bg rgb, min float64) rgb {
	if ratio(c, bg) >= min {
		return c
	}
	to := extreme(bg)
	for t := 0.02; t < 1; t += 0.02 {
		if m := mix(c, to, t); ratio(m, bg) >= min {
			return m
		}
	}
	return to
}

// soften is text moved toward bg by up to most, as far as it still reads at
// 4.6:1 on bg and on every tint the surface draws (fills, selected rows,
// status tints: under also); text that does not read stays as it is.
func soften(text, bg rgb, most float64, under ...rgb) rgb {
	best := text
	for t := 0.01; t <= most+0.001; t += 0.01 {
		c := mix(text, bg, t)
		if ratio(c, bg) < textContrast {
			break
		}
		for _, u := range under {
			if ratio(c, u) < textContrast {
				return best
			}
		}
		best = c
	}
	return best
}

// ensureTinted is ensure for a colour that also sits on its own tint (a
// status pill: tint of c over bg) and must read there too.
func ensureTinted(c, bg rgb, min, tint float64) rgb {
	ok := func(m rgb) bool { return ratio(m, bg) >= min && ratio(m, mix(bg, m, tint)) >= min }
	if ok(c) {
		return c
	}
	to := extreme(bg)
	for t := 0.02; t < 1; t += 0.02 {
		if m := mix(c, to, t); ok(m) {
			return m
		}
	}
	return to
}

// textOn is the text a surface shows: the explicit colour when one is set
// (honoured as given), else the first candidate that reads at 4.5:1 on bg,
// else one derived from bg.
func textOn(bg rgb, explicit string, candidates ...string) rgb {
	if c, ok := parseColor(explicit); ok {
		return c
	}
	for _, s := range candidates {
		if c, ok := parseColor(s); ok && ratio(c, bg) >= textContrast {
			return c
		}
	}
	return readable(bg)
}

// fillOf is a fill on bg (a subdued box, a hovered row, a placeholder
// panel): share of the text mixed in, or, where that would leave the text
// below 4.6:1 (a middle-tone page), share of the other extreme, so the fill
// moves away from the text instead.
func fillOf(bg, text rgb, share float64) rgb {
	if f := mix(bg, text, share); ratio(text, f) >= textContrast || ratio(text, bg) < textContrast {
		return f
	}
	away := white
	if text.luminance() > bg.luminance() {
		away = black
	}
	return mix(bg, away, share)
}

// shade is a surface one step off bg, for the order summary beside an
// explicit main and for the account pages' cards (Shopify's section
// styling): white on a light page, a lighter step on a middle or dark one.
func shade(bg rgb) rgb {
	l := bg.luminance()
	switch {
	case l >= 0.5:
		return white
	case extreme(bg) == black:
		return mix(bg, white, 0.25)
	default:
		return mix(bg, white, 0.07)
	}
}

// shared are the colours every surface takes, before they are made to read there.
type shared struct {
	accent, button, buttonText, control, critical string
	filled                                        bool
}

// surfaceColors derives every colour of a surface from its background and text.
func surfaceColors(bg, text rgb, s shared) map[string]string {
	out := map[string]string{"bg": bg.String(), "text": text.String()}
	// Product photos blend their own white ground into a light surface (multiply); on a dark one they show as they are.
	out["blend"] = "normal"
	if bg.luminance() >= 0.5 {
		out["blend"] = "multiply"
	}
	accent, ok := parseColor(s.accent)
	if !ok {
		accent = text
	}
	ui := ensure(accent, bg, uiContrast)
	critical, ok := parseColor(s.critical)
	if !ok {
		critical, _ = parseColor(defaultBrand().Error)
	}
	status := map[string]rgb{"critical": ensureTinted(critical, bg, statusContrast, tintShare)}
	for role, hue := range map[string]string{"success": successHue, "info": infoHue, "warning": warningHue} {
		c, _ := parseColor(hue)
		status[role] = ensureTinted(c, bg, statusContrast, tintShare)
	}
	// What text on this surface also sits on: its fills and selected rows (up
	// to fillShare of the text or the accent) and its status tints.
	under := []rgb{fillOf(bg, text, fillShare), mix(bg, ui, fillShare)}
	for _, c := range status {
		under = append(under, mix(bg, c, tintShare))
	}
	out["text-2"] = soften(text, bg, 0.2, under...).String()
	out["subdued"] = soften(text, bg, 0.45, under...).String()
	out["border"] = mix(bg, text, 0.12).String()
	out["border-strong"] = mix(bg, text, 0.24).String()
	out["fill"] = fillOf(bg, text, 0.045).String()
	out["fill-2"] = fillOf(bg, text, fillShare).String()
	field := bg
	if c, ok := parseColor(s.control); ok {
		field = c
	} else if s.filled {
		field = mix(bg, text, 0.05)
	}
	fieldText := text
	if ratio(text, field) < textContrast {
		fieldText = readable(field)
	}
	out["field"], out["field-text"] = field.String(), fieldText.String()
	out["field-border"] = mix(field, fieldText, 0.28).String()
	out["placeholder"] = soften(fieldText, field, 0.45, fillOf(field, fieldText, fillShare), mix(field, ui, fillShare)).String()
	out["accent"], out["accent-text"] = ui.String(), readable(ui).String()
	out["link"] = ensure(accent, bg, textContrast).String()
	for role, c := range status {
		out[role] = c.String()
	}
	button, ok := parseColor(s.button)
	if !ok {
		button = accent
	}
	out["button"] = button.String()
	if c, ok := parseColor(s.buttonText); ok {
		out["button-text"] = c.String()
	} else {
		out["button-text"] = readable(button).String()
	}
	return out
}

// SurfacePalette is every surface's colours by role (Surfaces, SurfaceRoles).
type SurfacePalette map[string]map[string]string

// Palette resolves the brand's surfaces: Branding's per-surface colours
// (Brand.Branding) over what each follows, then every
// colour derived.
//
//   - Checkout main: its background, else the theme's lighter tone (the
//     form reads best there); text explicit, else the theme's text where it
//     reads, else derived.
//   - Order summary: its background, else the theme's other tone softened
//     toward main (or, beside an explicit main, a step off it); text
//     explicit, else main's where it reads, else derived.
//   - Checkout header and footer: their background, else main's; text likewise.
//   - Account main: its background, else a
//     near-white page; account cards and sections a step off it; the
//     account header its background, else the cards' colour.
//   - Sign-in: its background, else the account main background when set,
//     else the cards' colour; its accent and button, else the shared ones.
func (b Brand) Palette() SurfacePalette {
	d := defaultBrand()
	colour := func(v, fallback string) rgb {
		if c, ok := parseColor(v); ok && cssColor.MatchString(v) {
			return c
		}
		c, _ := parseColor(fallback)
		return c
	}
	p := b.Branding
	set := func(v string) bool { _, ok := parseColor(v); return ok }
	themeText := b.Text
	if !set(themeText) {
		themeText = d.Text
	}
	sh := shared{accent: b.Accent, button: b.Button, buttonText: b.ButtonText, control: p.Colors.Control, critical: b.Error, filled: b.FilledFields}
	if !set(sh.accent) {
		sh.accent = d.Accent
	}
	if !set(sh.button) {
		sh.button = sh.accent
		if !set(sh.buttonText) {
			sh.buttonText = b.AccentText
		}
	}
	out := SurfacePalette{}

	// Checkout family.
	var mainBg, summaryBg rgb
	if set(p.Checkout.Main.Background) || set(p.Checkout.OrderSummary.Background) {
		mainBg = colour(p.Checkout.Main.Background, b.Background)
		if set(p.Checkout.OrderSummary.Background) {
			summaryBg = colour(p.Checkout.OrderSummary.Background, d.Surface)
		} else {
			summaryBg = shade(mainBg)
			if summaryBg == mainBg {
				summaryBg = mix(mainBg, black, 0.04)
			}
		}
	} else {
		page, panel := colour(b.Background, d.Background), colour(b.Surface, d.Surface)
		if panel.luminance() > page.luminance() {
			page, panel = panel, page
		}
		mainBg, summaryBg = page, mix(page, panel, 0.52)
	}
	mainText := textOn(mainBg, p.Checkout.Main.Text, themeText)
	out["main"] = surfaceColors(mainBg, mainText, sh)
	out["summary"] = surfaceColors(summaryBg, textOn(summaryBg, p.Checkout.OrderSummary.Text, mainText.String(), themeText), sh)
	for _, part := range []struct {
		name string
		s    settings.BrandingSurface
	}{{"header", p.Checkout.Header}, {"footer", p.Checkout.Footer}} {
		bg := colour(part.s.Background, mainBg.String())
		out[part.name] = surfaceColors(bg, textOn(bg, part.s.Text, mainText.String(), themeText), sh)
	}

	// Adjacent light (or dark) tones share one set of edges. Take the
	// edges from the tone closer to the ink so neither loses contrast.
	if out["main"]["text"] == out["summary"]["text"] && ratio(mainBg, summaryBg) <= 1.1 {
		source := out["main"]
		if ratio(summaryBg, mainText) < ratio(mainBg, mainText) {
			source = out["summary"]
		}
		for _, name := range []string{"main", "summary", "header", "footer"} {
			surface := out[name]
			if surface["text"] == source["text"] && (surface["bg"] == mainBg.String() || surface["bg"] == summaryBg.String()) {
				for _, role := range []string{"border", "border-strong", "field-border"} {
					surface[role] = source[role]
				}
			}
		}
	}

	// Customer accounts.
	acBg := colour(p.CustomerAccounts.Main.Background, accountCanvas)
	acText := textOn(acBg, p.CustomerAccounts.Main.Text, themeText)
	out["ac-main"] = surfaceColors(acBg, acText, sh)
	sectionBg := shade(acBg)
	out["ac-section"] = surfaceColors(sectionBg, textOn(sectionBg, "", acText.String(), themeText), sh)
	headerBg := colour(p.CustomerAccounts.Header.Background, sectionBg.String())
	out["ac-header"] = surfaceColors(headerBg, textOn(headerBg, p.CustomerAccounts.Header.Text, acText.String(), themeText), sh)

	// Sign-in.
	signBg := sectionBg
	if set(p.CustomerAccounts.Main.Background) {
		signBg = acBg
	}
	signBg = colour(p.SignIn.Background, signBg.String())
	sign := sh
	if set(p.SignIn.Accent) {
		sign.accent = p.SignIn.Accent
	}
	if set(p.SignIn.Button) {
		sign.button, sign.buttonText = p.SignIn.Button, ""
	}
	if set(p.SignIn.ButtonText) {
		sign.buttonText = p.SignIn.ButtonText
	}
	out["signin"] = surfaceColors(signBg, textOn(signBg, p.SignIn.Text, acText.String(), themeText), sign)
	return out
}

// CSS is the palette as custom properties (--merqa-<surface>-<role>), and
// --merqa-footer-pad: room around the footer's text when its background is its own.
func (p SurfacePalette) CSS() string {
	var out strings.Builder
	out.WriteString(":root{")
	for _, s := range Surfaces {
		for _, role := range SurfaceRoles {
			if v, ok := p[s][role]; ok {
				fmt.Fprintf(&out, "--merqa-%s-%s:%s;", s, role, v)
			}
		}
	}
	pad := "0px"
	if p["footer"]["bg"] != p["main"]["bg"] {
		pad = "16px"
	}
	fmt.Fprintf(&out, "--merqa-footer-pad:%s}", pad)
	return out.String()
}
