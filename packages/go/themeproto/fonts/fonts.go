package fonts

import (
	"fmt"
	"regexp"
)

// The font library (architecture §4.4.1). A font_picker setting saves a
// handle in Shopify's shape, "<family>_<n|i><weight/100>" ("inter_n4",
// "playfair_display_i7"). The host collects the families a page uses
// (CollectFontHandles), loads them from its store and passes them in
// Renderer.Fonts; settings then resolve to Font drops with real files.

// FontFamily is one family of the library as the renderer needs it.
type FontFamily struct {
	Handle   string     `json:"handle"`
	Name     string     `json:"name"`
	Fallback string     `json:"fallback"`
	Faces    []FontFace `json:"faces"`
}

// FontFace is one file: a style and weight for one subset of characters.
type FontFace struct {
	Style        string `json:"style"` // normal | italic
	Weight       int    `json:"weight"`
	Subset       string `json:"subset,omitempty"`
	UnicodeRange string `json:"unicode_range,omitempty"`
	URL          string `json:"url"`
	Format       string `json:"format"` // woff2 | woff
}

var (
	fontHandle     = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]{0,62})_([ni])([1-9])$`)
	FontFamilyName = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,62}$`)
)

// systemFonts are Shopify's system font families: no files, the platform's
// stack. "system-ui" reads as sans-serif.
var systemFonts = map[string][2]string{
	"sans-serif": {"system-ui", `-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif`},
	"system-ui":  {"system-ui", `-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif`},
	"serif":      {"ui-serif", `Georgia, "Times New Roman", Times, serif`},
	"monospace":  {"ui-monospace", `SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace`},
}

// SystemFontStack is the CSS stack of a system family ("sans-serif",
// "serif", "monospace", "system-ui"); ok is false for any other family.
func SystemFontStack(family string) (string, bool) {
	system, ok := systemFonts[family]
	if !ok {
		return "", false
	}
	return system[0] + ", " + system[1], true
}

// ParseFontHandle splits a handle into family, style and weight.
func ParseFontHandle(handle string) (family, style string, weight int, ok bool) {
	m := fontHandle.FindStringSubmatch(handle)
	if m == nil {
		return "", "", 0, false
	}
	style = "normal"
	if m[2] == "i" {
		style = "italic"
	}
	return m[1], style, int(m[3][0]-'0') * 100, true
}

// FontHandle is the handle of one style and weight of a family.
func FontHandle(family, style string, weight int) string {
	letter := "n"
	if style == "italic" {
		letter = "i"
	}
	return fmt.Sprintf("%s_%s%d", family, letter, weight/100)
}

func SystemFont(name string) ([2]string, bool) { f, ok := systemFonts[name]; return f, ok }

// unicodeRange is CSS unicode-range: comma-separated U+ code points,
// ranges or wildcards, and nothing else.
var unicodeRange = regexp.MustCompile(`^[Uu]\+[0-9A-Fa-f?]{1,6}(-[0-9A-Fa-f]{1,6})?(\s*,\s*[Uu]\+[0-9A-Fa-f?]{1,6}(-[0-9A-Fa-f]{1,6})?)*$`)

// MaxUnicodeRange bounds a unicode-range value; Fontsource's longest
// subset ranges are a few KiB.
const MaxUnicodeRange = 8 << 10

// ValidUnicodeRange reports whether r is a CSS unicode-range value (e.g.
// "U+0000-00FF, U+0131") that may be printed into a stylesheet as is.
func ValidUnicodeRange(r string) bool {
	return len(r) <= MaxUnicodeRange && unicodeRange.MatchString(r)
}
