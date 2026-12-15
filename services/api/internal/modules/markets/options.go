package markets

import (
	"slices"
	"strings"
	"sync"

	"golang.org/x/text/currency"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
	"golang.org/x/text/message"
)

// What a market may name: the countries, currencies and languages the platform knows, from the Unicode
// CLDR data the Go text packages carry (the same source as the store settings' country and currency
// choices), and the states and provinces a sub-region market may list.

// subdivisions are the states and provinces a market may list as members (market-inheritance.md
// "Sub-region markets"), by country: "code name" pairs.
var subdivisions = map[string]string{
	"US": "AL Alabama|AK Alaska|AZ Arizona|AR Arkansas|CA California|CO Colorado|CT Connecticut|DE Delaware|DC District of Columbia|FL Florida|GA Georgia|HI Hawaii|ID Idaho|IL Illinois|IN Indiana|IA Iowa|KS Kansas|KY Kentucky|LA Louisiana|ME Maine|MD Maryland|MA Massachusetts|MI Michigan|MN Minnesota|MS Mississippi|MO Missouri|MT Montana|NE Nebraska|NV Nevada|NH New Hampshire|NJ New Jersey|NM New Mexico|NY New York|NC North Carolina|ND North Dakota|OH Ohio|OK Oklahoma|OR Oregon|PA Pennsylvania|RI Rhode Island|SC South Carolina|SD South Dakota|TN Tennessee|TX Texas|UT Utah|VT Vermont|VA Virginia|WA Washington|WV West Virginia|WI Wisconsin|WY Wyoming",
	"CA": "AB Alberta|BC British Columbia|MB Manitoba|NB New Brunswick|NL Newfoundland and Labrador|NT Northwest Territories|NS Nova Scotia|NU Nunavut|ON Ontario|PE Prince Edward Island|QC Quebec|SK Saskatchewan|YT Yukon Territory",
	"AU": "ACT Australian Capital Territory|NSW New South Wales|NT Northern Territory|QLD Queensland|SA South Australia|TAS Tasmania|VIC Victoria|WA Western Australia",
}

var catalog = sync.OnceValue(func() *MarketOptions {
	out := &MarketOptions{Countries: []MarketCountry{}, Currencies: []MarketCurrency{}, Languages: []MarketLanguage{}}
	for _, r := range language.Supported.Regions() {
		code := r.String()
		if !r.IsCountry() || len(code) != 2 {
			continue
		}
		states := []MarketState{}
		for _, pair := range strings.Split(subdivisions[code], "|") {
			if state, name, ok := strings.Cut(pair, " "); ok {
				states = append(states, MarketState{Code: code + ":" + state, Name: name})
			}
		}
		out.Countries = append(out.Countries, MarketCountry{Code: code, Name: display.English.Regions().Name(r), States: states})
	}
	slices.SortFunc(out.Countries, func(a, b MarketCountry) int { return strings.Compare(a.Code, b.Code) })

	printer := message.NewPrinter(language.English)
	seen := map[string]bool{}
	for it := currency.Query(); it.Next(); {
		unit := it.Unit()
		if code := unit.String(); !seen[code] {
			seen[code] = true
			// ponytail: the text packages carry no currency names, so a currency is named by its code.
			out.Currencies = append(out.Currencies, MarketCurrency{Code: code, Name: code, Symbol: printer.Sprint(currency.Symbol(unit))})
		}
	}
	slices.SortFunc(out.Currencies, func(a, b MarketCurrency) int { return strings.Compare(a.Code, b.Code) })

	// Market languages are language_REGION locales: every language the data names in itself, with the
	// region it is written for (its likely one when the tag names none).
	locales := map[string]bool{}
	for _, tag := range display.Supported.Tags() {
		base, _ := tag.Base()
		r, _ := tag.Region()
		locale := base.String() + "_" + r.String()
		if !marketLocale.MatchString(locale) || locales[locale] || strings.Count(tag.String(), "-") > 1 {
			continue
		}
		name := display.Self.Name(language.Make(base.String()))
		if regional := display.Regions(tag).Name(r); name != "" && regional != "" {
			name += " (" + regional + ")"
		}
		if name == "" {
			name = locale
		}
		locales[locale] = true
		out.Languages = append(out.Languages, MarketLanguage{Locale: locale, Name: name})
	}
	slices.SortFunc(out.Languages, func(a, b MarketLanguage) int {
		// The platform's own language leads the picker.
		if (a.Locale == "en_US") != (b.Locale == "en_US") {
			if a.Locale == "en_US" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Locale, b.Locale)
	})
	return out
})

// countryName is a known country's English name; "" for a code that is not a country.
func countryName(code string) string {
	countries := catalog().Countries
	if i, ok := slices.BinarySearchFunc(countries, code, func(c MarketCountry, code string) int { return strings.Compare(c.Code, code) }); ok {
		return countries[i].Name
	}
	return ""
}

func knownState(country, state string) bool {
	return slices.ContainsFunc(states(country), func(s string) bool { return s == state })
}

// states are a country's state codes; none for a country whose states the platform does not list.
func states(country string) []string {
	var out []string
	for _, pair := range strings.Split(subdivisions[country], "|") {
		if state, _, ok := strings.Cut(pair, " "); ok {
			out = append(out, state)
		}
	}
	return out
}

func knownCurrency(code string) bool {
	currencies := catalog().Currencies
	_, ok := slices.BinarySearchFunc(currencies, code, func(c MarketCurrency, code string) int { return strings.Compare(c.Code, code) })
	return ok
}

// pickerOptions are the catalog with the languages the store's markets already use but the catalog does
// not list, so the editor can show them.
func pickerOptions(rows []row) *MarketOptions {
	base := catalog()
	out := &MarketOptions{Countries: base.Countries, Currencies: base.Currencies, Languages: base.Languages}
	for _, m := range rows {
		for _, locale := range m.Languages {
			if !slices.ContainsFunc(out.Languages, func(l MarketLanguage) bool { return l.Locale == locale }) {
				out.Languages = append(slices.Clone(out.Languages), MarketLanguage{Locale: locale, Name: locale})
			}
		}
	}
	return out
}

func localizedCountry(code, locale string) string {
	r, err := language.ParseRegion(code)
	if err != nil {
		return ""
	}
	return display.Regions(language.Make(locale)).Name(r)
}
