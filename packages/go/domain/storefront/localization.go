package storefront

import (
	"fmt"
	"html"
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	bridge "tabcommerce.io/domain/storefront/data"
)

// rtlScripts are the scripts written right to left.
var rtlScripts = map[string]bool{"Arab": true, "Hebr": true, "Thaa": true, "Syrc": true, "Nkoo": true, "Adlm": true, "Rohg": true}

// LanguageDrop describes a WordPress locale (fr_FR) for themes: iso_code is
// the language (fr), or the BCP 47 tag (pt-BR) when the market offers two
// variants of it; name is the language in itself (français).
func LanguageDrop(locale string, siblings []string) map[string]interface{} {
	tag := strings.ReplaceAll(locale, "_", "-")
	base, _, _ := strings.Cut(tag, "-")
	code := base
	same := 0
	for _, other := range siblings {
		if b, _, _ := strings.Cut(strings.ReplaceAll(other, "_", "-"), "-"); b == base {
			same++
		}
	}
	if same > 1 {
		code = tag
	}
	parsed := language.Make(code)
	name := display.Self.Name(parsed)
	if name == "" {
		name = code
	}
	script, _ := parsed.Script()
	dir := "ltr"
	if rtlScripts[script.String()] {
		dir = "rtl"
	}
	return map[string]interface{}{"iso_code": strings.ToLower(code), "locale": locale, "name": name, "dir": dir}
}

// LocalizationDrop is the theme's `localization` object: the request's
// language and market, and the other languages and markets to switch to
// (each linking to this page there when it exists, else to that home page).
func LocalizationDrop(dir *bridge.MarketDirectory, sel Selection, shopLocale string, alternates []bridge.Alternate) map[string]interface{} {
	locale := sel.Locale
	if locale == "" {
		locale = shopLocale
	}
	if locale == "" {
		locale = "en_US"
	}
	out := map[string]interface{}{
		"language":            LanguageDrop(locale, sel.Market.Languages),
		"market":              nil,
		"available_languages": []interface{}{},
		"available_markets":   []interface{}{},
	}
	if sel.Market.ID == "" {
		return out
	}
	here := map[string]string{}
	for _, a := range alternates {
		here[a.Market+"/"+a.Locale] = a.URL
	}
	link := func(m bridge.Market, p bridge.MarketPath) string {
		if url, ok := here[m.ID+"/"+p.Locale]; ok {
			return CanonicalMarketURL(dir, m.ID, url)
		}
		return CanonicalMarketURL(dir, m.ID, p.Prefix+"/")
	}
	out["market"] = MarketDrop(sel.Market, "", true)
	languages := make([]interface{}, 0, len(sel.Market.Paths))
	for _, p := range sel.Market.Paths {
		drop := LanguageDrop(p.Locale, sel.Market.Languages)
		drop["url"] = link(sel.Market, p)
		drop["current"] = p.Locale == sel.Locale
		languages = append(languages, drop)
	}
	out["available_languages"] = languages
	list := make([]interface{}, 0, len(dir.Markets))
	for _, m := range dir.Markets {
		url := "/"
		if len(m.Paths) > 0 {
			url = link(m, m.Paths[0])
		}
		list = append(list, MarketDrop(m, url, m.ID == sel.Market.ID))
	}
	out["available_markets"] = list
	return out
}

func MarketDrop(m bridge.Market, url string, current bool) map[string]interface{} {
	countries := make([]interface{}, 0, len(m.Countries))
	for _, c := range m.Countries {
		countries = append(countries, c)
	}
	drop := map[string]interface{}{"id": m.ID, "name": m.Name, "currency": m.Currency, "primary": m.Primary, "countries": countries, "current": current}
	if url != "" {
		drop["url"] = url
	}
	return drop
}

// HreflangLinks are the alternate-language links of a page, absolute on the
// request origin. A page with one version has none.
func HreflangLinks(origin string, alternates []bridge.Alternate, dir *bridge.MarketDirectory) string {
	known := map[string]bool{}
	if dir != nil {
		for _, m := range dir.Markets {
			for _, p := range m.Paths {
				known[m.ID+"/"+p.Locale] = true
			}
		}
	}
	visible := make([]bridge.Alternate, 0, len(alternates))
	versions := map[string]bool{}
	for _, a := range alternates {
		if known[a.Market+"/"+a.Locale] {
			visible = append(visible, a)
			versions[a.Market+"/"+a.Locale] = true
		}
	}
	// Count market languages, since a hidden primary can leave two versions without x-default.
	if len(versions) < 2 {
		return ""
	}
	var b strings.Builder
	for _, a := range visible {
		fmt.Fprintf(&b, `<link rel="alternate" hreflang="%s" href="%s">`, html.EscapeString(a.Hreflang), html.EscapeString(alternateURL(origin, dir, a)))
	}
	return b.String()
}

func alternateURL(origin string, dir *bridge.MarketDirectory, a bridge.Alternate) string {
	if dir != nil {
		if u := CanonicalMarketURL(dir, a.Market, a.URL); strings.HasPrefix(u, "https://") {
			return u
		}
	}
	return origin + a.URL
}
