package storefront

import (
	"strings"
	"tabcommerce.io/domain/storefront/data"
)

// Selection is the market and language a request runs in. The zero value
// is a store without markets.
type Selection struct {
	Market data.Market
	Locale string
	// Prefix is this market language's URL prefix ("" or "/eu", "/eu/de").
	Prefix string
}

// Context is what Bridge calls carry. A store without markets sends none.
func (s Selection) Context() data.Context {
	if s.Market.ID == "" {
		return data.Context{}
	}
	return data.Context{Market: s.Market.ID, Locale: s.Locale}
}

// Resolve picks the market language whose prefix is the longest one path
// starts with (the primary market's default, prefix "", always matches) and
// returns the path without it. redirect is set when path is a prefix
// without its trailing slash.
func Resolve(dir *data.MarketDirectory, path string) (sel Selection, rest, redirect string) {
	if path == "" {
		path = "/"
	}
	found := false
	for _, m := range dir.Markets {
		for _, p := range m.Paths {
			if (path == p.Prefix || strings.HasPrefix(path, p.Prefix+"/")) && (!found || len(p.Prefix) > len(sel.Prefix)) {
				sel, found = Selection{Market: m, Locale: p.Locale, Prefix: p.Prefix}, true
			}
		}
	}
	if !found {
		return Selection{}, path, ""
	}
	if path == sel.Prefix && sel.Prefix != "" {
		return sel, "", sel.Prefix + "/"
	}
	return sel, strings.TrimPrefix(path, sel.Prefix), ""
}

// Find is the selection for a market id and locale chosen by name (the
// public catalog API). Empty market means the primary one; empty locale the
// market's default language.
func Find(dir *data.MarketDirectory, market, locale string) (Selection, bool) {
	for _, m := range dir.Markets {
		if m.ID != market && (market != "" || !m.Primary) {
			continue
		}
		for _, p := range m.Paths {
			if p.Locale == locale || locale == "" {
				return Selection{Market: m, Locale: p.Locale, Prefix: p.Prefix}, true
			}
		}
		return Selection{}, false
	}
	// A store without markets accepts only "no choice".
	return Selection{}, market == "" && locale == "" && len(dir.Markets) == 0
}

// PrimaryOnly restricts an edition's view without changing the cached directory.
// An invalid/missing primary default yields no selections, never a secondary.
func PrimaryOnly(dir *data.MarketDirectory) *data.MarketDirectory {
	if dir == nil {
		return nil
	}
	out := *dir
	out.Markets = []data.Market{}
	// Only the primary default language is served: retired prefixes land there.
	out.RetiredPrefixes = make([]data.RetiredPrefix, 0, len(dir.RetiredPrefixes))
	for _, p := range dir.RetiredPrefixes {
		out.RetiredPrefixes = append(out.RetiredPrefixes, data.RetiredPrefix{Prefix: p.Prefix})
	}
	for _, m := range dir.Markets {
		if !m.Primary {
			continue
		}
		for _, p := range m.Paths {
			if p.Prefix != "" {
				continue
			}
			m.Paths = []data.MarketPath{p}
			m.Languages = []string{p.Locale}
			m.Countries = append([]string{}, m.Countries...)
			out.Markets = []data.Market{m}
			return &out
		}
	}
	return &out
}

// WithdrawalEnabled also reads directories stored before Bridge sent this flag.
// Those entries already list the destinations served by this storefront.
func (s Selection) WithdrawalEnabled() bool {
	if s.Market.WithdrawalEnabled != nil {
		return *s.Market.WithdrawalEnabled
	}
	for _, member := range s.Market.Countries {
		cc, _, _ := strings.Cut(member, ":")
		switch cc {
		case "AT", "BE", "BG", "HR", "CY", "CZ", "DK", "EE", "FI", "FR", "DE", "GR", "HU", "IE", "IT", "LV", "LT", "LU", "MT", "NL", "PL", "PT", "RO", "SK", "SI", "ES", "SE", "IS", "LI", "NO":
			return true
		}
	}
	return false
}

// ConsentRequired also handles directories applied before the mode was introduced.
func (s Selection) ConsentRequired() bool {
	switch s.Market.ConsentMode {
	case "legacy":
		return false
	case "": // Derive from destinations in the applied directory.
	default:
		return true
	}
	if len(s.Market.Countries) == 0 {
		return true
	}
	for _, member := range s.Market.Countries {
		cc, _, _ := strings.Cut(member, ":")
		switch cc {
		case "AT", "BE", "BG", "HR", "CY", "CZ", "DK", "EE", "FI", "FR", "DE", "GR", "HU", "IE", "IT", "LV", "LT", "LU", "MT", "NL", "PL", "PT", "RO", "SK", "SI", "ES", "SE", "IS", "LI", "NO", "GB", "CH":
			return true
		}
	}
	return false
}

func (s Selection) ConsentMode() string {
	if s.ConsentRequired() {
		return "required"
	}
	return "legacy"
}
