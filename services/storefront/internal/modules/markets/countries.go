package markets

import (
	"slices"
	"strings"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// regions are the ISO 3166 country codes the language data knows.
var regions = func() []string {
	var out []string
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			code := string([]rune{a, b})
			if r, err := language.ParseRegion(code); err == nil && r.IsCountry() && r.String() == code && code != "ZZ" {
				out = append(out, code)
			}
		}
	}
	return out
}()

// Countries are the country codes a market sells to: its own (a "US:CA" region
// counts as its country), or every country when the market names none.
func Countries(sel Selection) []string {
	codes := []string{}
	for _, c := range sel.Market.Countries {
		if code, _, _ := strings.Cut(c, ":"); !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	if len(codes) == 0 {
		return slices.Clone(regions)
	}
	return codes
}

// CountryName is the country's name in the locale's language, or its code.
func CountryName(code, locale string) string {
	r, err := language.ParseRegion(code)
	if err != nil {
		return code
	}
	tag, err := language.Parse(strings.ReplaceAll(locale, "_", "-"))
	if err != nil {
		tag = language.English
	}
	if name := display.Regions(tag).Name(r); name != "" {
		return name
	}
	return code
}
