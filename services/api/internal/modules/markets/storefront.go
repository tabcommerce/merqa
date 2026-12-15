package markets

import "strings"

// IsStorefront is market-inheritance.md "Storefront market": the primary
// market, or an active market whose own policy keeps currency, catalogs or
// domain/language custom. A market without inheritance metadata (legacy) has
// all three of its own, so it is a storefront. A read derives the same
// (row.storefront); this is for markets that are not saved yet (plan limits).
func IsStorefront(m Market) bool {
	if m.Primary {
		return true
	}
	if (m.Active != nil && !*m.Active) || IsSubregion(m) {
		return false
	}
	p := m.Inheritance
	return p == nil || p.Currency != "inherit" || p.Catalogs != "inherit" || p.DomainLanguage != "inherit"
}

// IsSubregion is market-inheritance.md "Sub-region markets": a non-primary
// market with a state member (CC:SS). It customizes only shipping and is never
// a storefront.
func IsSubregion(m Market) bool {
	if m.Primary {
		return false
	}
	for _, c := range m.Countries {
		if strings.Contains(c, ":") {
			return true
		}
	}
	return false
}
