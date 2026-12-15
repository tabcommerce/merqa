package markets

import "testing"

// The rule matches market-inheritance.md "Storefront markets and destinations"
// and Bridge's derivation.
func TestStorefrontRule(t *testing.T) {
	off := false
	inherit := MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "custom"}
	with := func(change func(*MarketInheritance)) *MarketInheritance {
		p := inherit
		change(&p)
		return &p
	}
	for _, c := range []struct {
		name   string
		market Market
		want   bool
	}{
		{"primary", Market{Primary: true, Inheritance: &inherit}, true},
		{"legacy market without inheritance", Market{}, true},
		{"inherits currency, catalogs and domain/language", Market{Inheritance: &inherit}, false},
		{"own currency", Market{Inheritance: with(func(p *MarketInheritance) { p.Currency = "custom" })}, true},
		{"own catalogs", Market{Inheritance: with(func(p *MarketInheritance) { p.Catalogs = "custom" })}, true},
		{"own domain and languages", Market{Inheritance: with(func(p *MarketInheritance) { p.DomainLanguage = "custom" })}, true},
		{"own shipping does not make a storefront", Market{Inheritance: with(func(p *MarketInheritance) { p.Shipping = "custom" })}, false},
		{"inactive", Market{Active: &off, Inheritance: with(func(p *MarketInheritance) { p.Currency = "custom" })}, false},
	} {
		if got := IsStorefront(c.market); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// market-inheritance.md "Sub-region markets": a market with a state member is
// never a storefront, whatever its policy says; the primary always is.
func TestSubregionMarketIsNeverAStorefront(t *testing.T) {
	own := MarketInheritance{Currency: "custom", Catalogs: "custom", DomainLanguage: "custom", Shipping: "custom"}
	for _, c := range []struct {
		name   string
		market Market
		want   bool
	}{
		{"states only", Market{Countries: []string{"US:CA", "US:OR"}, Inheritance: &own}, false},
		{"countries and a state", Market{Countries: []string{"FR", "US:CA"}, Inheritance: &own}, false},
		{"legacy policy with a state", Market{Countries: []string{"US:CA"}}, false},
		{"countries only", Market{Countries: []string{"US", "CA"}, Inheritance: &own}, true},
	} {
		if got := IsStorefront(c.market); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
		if got := IsSubregion(c.market); got == c.want {
			t.Errorf("%s: IsSubregion %v", c.name, got)
		}
	}
	if IsSubregion(Market{Primary: true, Countries: []string{"US:CA"}}) {
		t.Error("the primary market is never a sub-region market")
	}
}
