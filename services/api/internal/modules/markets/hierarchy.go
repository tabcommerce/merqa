package markets

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// row is one market of the store's markets document as the rules read it (market-inheritance.md "Storage
// and delivery"): the stored keys, with the defaults a row without them has. Its JSON is the stored row.
type row struct {
	ConsentMode              string                              `json:"consent_mode,omitempty"`
	ConfirmationPolicies     *ConfirmationPolicies               `json:"confirmation_policies,omitempty"`
	CheckoutPolicies         *CheckoutPolicies                   `json:"checkout_policies,omitempty"`
	CheckoutAcknowledgements []CheckoutAcknowledgementDefinition `json:"checkout_acknowledgements,omitempty"`
	CheckoutButton           *CheckoutButton                     `json:"checkout_button,omitempty"`
	// WithdrawalSource is "custom" beside a stored withdrawal_enabled: the Storefront's directory reads the
	// pair (services/storefront/internal/modules/markets.Row).
	WithdrawalSource       string                         `json:"withdrawal_source,omitempty"`
	WithdrawalEnabled      *bool                          `json:"withdrawal_enabled,omitempty"`
	ShowUnitPrice          *bool                          `json:"show_unit_price,omitempty"`
	ShippingCostText       map[string]string              `json:"shipping_cost_text,omitempty"`
	ShowTaxShippingNotice  *bool                          `json:"show_tax_shipping_notice,omitempty"`
	ShowDeliveryTime       *bool                          `json:"show_delivery_time,omitempty"`
	ShowLowestPriorPrice   *bool                          `json:"show_lowest_prior_price,omitempty"`
	Active                 bool                           `json:"active"`
	Commerce               map[string]MarketCustomization `json:"commerce"`
	Inheritance            MarketInheritance              `json:"inheritance"`
	ParentID               string                         `json:"parent_id"`
	Domain                 string                         `json:"domain"`
	ID                     string                         `json:"id"`
	Name                   string                         `json:"name"`
	Primary                bool                           `json:"primary"`
	Countries              []string                       `json:"countries"`
	Currency               string                         `json:"currency"`
	CurrencyDecimals       int                            `json:"currency_decimals"`
	Rate                   string                         `json:"rate"`
	RateMode               string                         `json:"rate_mode"`
	PriceAdjustmentPercent float64                        `json:"price_adjustment_percent"`
	Rounding               string                         `json:"rounding"`
	Languages              []string                       `json:"languages"`

	// given are the keys the row carried, and policy its inheritance object as written (nil: none).
	given  map[string]bool
	policy map[string]string
}

// defaultPolicy is the policy of a row stored without one (a legacy market): its currency, catalogs and
// domain/language are its own, and its shipping follows its parent (shipping.md "Shipping source").
var defaultPolicy = MarketInheritance{Currency: "custom", Catalogs: "custom", DomainLanguage: "custom", Shipping: "inherit"}

// policyOf is a row's effective policy: shipping is custom or inherit (a row without it, or with the
// legacy "shared", inherits), and Store default's is always its own.
func policyOf(written map[string]string, primary bool) MarketInheritance {
	p := defaultPolicy
	if written != nil {
		p = MarketInheritance{Currency: written["currency"], Catalogs: written["catalogs"], DomainLanguage: written["domain_language"], Shipping: written["shipping"]}
	}
	if p.Shipping == "" || p.Shipping == "shared" {
		p.Shipping = "inherit"
	}
	if primary {
		p.Shipping = "custom"
	}
	return p
}

// region splits a member code into its country and state ("" for a whole country).
func region(code string) (country, state string) {
	country, state, _ = strings.Cut(code, ":")
	return country, state
}

// subregion is market-inheritance.md "Sub-region markets": a non-primary market with a state member.
func (r row) subregion() bool {
	return !r.Primary && slices.ContainsFunc(r.Countries, func(c string) bool { return strings.Contains(c, ":") })
}

func (r row) customCommerce() bool {
	for _, group := range r.Commerce {
		if group.Source == "custom" {
			return true
		}
	}
	return false
}

// shippingOnly: the market customizes only shipping by policy, whatever its active state. Only such
// markets may partially overlap (market-inheritance.md "Overlapping markets").
func (r row) shippingOnly() bool {
	p := r.Inheritance
	return !r.Primary && p.Currency == "inherit" && p.Catalogs == "inherit" && p.DomainLanguage == "inherit" && !r.customCommerce()
}

// storefront is market-inheritance.md "Storefront markets and destinations": the primary market, or an
// active market of whole countries that customizes currency, catalogs or domain/language.
func (r row) storefront() bool {
	if r.Primary {
		return true
	}
	if !r.Active || r.subregion() {
		return false
	}
	p := r.Inheritance
	return p.Currency != "inherit" || p.Catalogs != "inherit" || p.DomainLanguage != "inherit"
}

// covers: the members cover an address, by its country or by its state.
func covers(members []string, country, state string) bool {
	return slices.Contains(members, country) || (state != "" && slices.Contains(members, country+":"+state))
}

// contains: every member of inner is covered by outer (a country covers its states).
func contains(outer, inner []string) bool {
	for _, code := range inner {
		if country, state := region(code); !covers(outer, country, state) {
			return false
		}
	}
	return true
}

// overlaps: the two member lists cover a common place.
func overlaps(a, b []string) bool {
	for _, pair := range [][2][]string{{a, b}, {b, a}} {
		for _, code := range pair[0] {
			if country, state := region(code); covers(pair[1], country, state) {
				return true
			}
		}
	}
	return false
}

// specificFirst orders markets whose coverage forms a chain, the most specific first.
func specificFirst(a, b row) int {
	ab, ba := contains(b.Countries, a.Countries), contains(a.Countries, b.Countries)
	switch {
	case ab && !ba:
		return -1
	case ba && !ab:
		return 1
	}
	return cmp.Compare(len(a.Countries), len(b.Countries))
}

func label(r row) string {
	if r.given["name"] {
		return r.Name
	}
	return r.ID
}

// hierarchyProblem says why a proposed list is not a hierarchy, or "".
func hierarchyProblem(rows []row) string {
	for _, m := range rows {
		if !m.given["id"] || !m.given["primary"] || !m.given["countries"] {
			return "Invalid market identity or countries."
		}
		seen := map[string]bool{}
		for _, code := range m.Countries {
			if seen[code] {
				return "Choose each country once."
			}
			seen[code] = true
		}
		for _, code := range m.Countries {
			country, state := region(code)
			if state != "" && m.Primary {
				return "Store default includes whole countries only."
			}
			if state != "" && slices.Contains(m.Countries, country) {
				return "Choose a country or its states, not both."
			}
		}
		if m.policy != nil {
			if shipping, ok := m.policy["shipping"]; ok && shipping != "custom" && shipping != "inherit" {
				return "Shipping is custom or inherit."
			}
			for key := range m.policy {
				if key != "currency" && key != "catalogs" && key != "domain_language" && key != "shipping" {
					return "Provide the complete inheritance policy."
				}
			}
			for _, key := range []string{"currency", "catalogs", "domain_language"} {
				if _, ok := m.policy[key]; !ok {
					return "Provide the complete inheritance policy."
				}
			}
		}
		p := policyOf(m.policy, m.Primary)
		for _, mode := range []string{p.Currency, p.Catalogs, p.DomainLanguage, p.Shipping} {
			if (mode != "custom" && mode != "inherit") || (m.Primary && mode == "inherit") {
				return "Invalid inheritance mode; Store default cannot inherit."
			}
		}
		if m.Primary && m.policy != nil && m.policy["shipping"] == "inherit" {
			return "Invalid inheritance mode; Store default cannot inherit."
		}
		// Sub-region markets customize only shipping; dormant commerce values may stay inherited.
		if m.subregion() && (p.Currency != "inherit" || p.Catalogs != "inherit" || p.DomainLanguage != "inherit" || m.customCommerce()) {
			return "A market with states or provinces can customize only shipping."
		}
	}
	// Equal coverage is ambiguous, Store default's included. Partial overlaps are allowed between markets
	// that customize only shipping: an address in both sees both markets' shipping options; storefronts own
	// whole countries. Store default covers its own countries like any market and never customizes only
	// shipping: another market may sit inside its coverage (its child), not contain it or partly overlap it.
	for i, a := range rows {
		for _, b := range rows[i+1:] {
			if !overlaps(a.Countries, b.Countries) {
				continue
			}
			ab, ba := contains(b.Countries, a.Countries), contains(a.Countries, b.Countries)
			if a.Primary || b.Primary {
				inside, other, holds := ab, a, ba
				if a.Primary {
					inside, other, holds = ba, b, ab
				}
				name := label(other)
				switch {
				case inside && holds:
					return fmt.Sprintf("%s includes exactly the countries of Store default, which already sells there. Remove it, or choose other countries.", name)
				case holds:
					return fmt.Sprintf("%s includes every country of Store default. Remove Store default's countries from it; Store default sells there.", name)
				case !inside:
					return fmt.Sprintf("%s shares only some of its countries or regions with Store default. Keep it inside Store default's countries, or separate from them.", name)
				}
				continue
			}
			if ab && ba {
				return "Two markets cannot include exactly the same countries and regions."
			}
			sa, sb := a, b
			sa.Inheritance, sb.Inheritance = policyOf(a.policy, a.Primary), policyOf(b.policy, b.Primary)
			if !ab && !ba && !(sa.shippingOnly() && sb.shippingOnly()) {
				return "Only markets that customize just shipping can share countries or regions; a market with its own currency, catalog, domain or settings must be separate from, or nested in, the others."
			}
		}
	}
	// One parent per market: a market inside two overlapping markets would have two.
	for _, m := range rows {
		if m.Primary || len(m.Countries) == 0 {
			continue
		}
		var outer []row
		for _, p := range rows {
			if !p.Primary && p.ID != m.ID && contains(p.Countries, m.Countries) && !contains(m.Countries, p.Countries) {
				outer = append(outer, p)
			}
		}
		for i, x := range outer {
			for _, y := range outer[i+1:] {
				if !contains(x.Countries, y.Countries) && !contains(y.Countries, x.Countries) {
					return fmt.Sprintf("%s is inside two overlapping markets (%s and %s); a market can have only one parent.", label(m), label(x), label(y))
				}
			}
		}
	}
	return ""
}

// resolve gives every row its policy, its parent (the smallest other non-primary market strictly
// containing it, by coverage, whatever the input order) and the values it inherits: the currency group
// and the domain and languages come from the parent, or from Store default for a market without one.
func resolve(rows []row) []row {
	byID := make(map[string]row, len(rows))
	order := make([]string, 0, len(rows))
	var primary *row
	for _, m := range rows {
		// The resolved row's keys are its own: an inherited value counts as given when its source gave it.
		given := make(map[string]bool, len(m.given))
		maps.Copy(given, m.given)
		m.given = given
		if !m.given["active"] {
			m.Active = true
		}
		if m.Commerce == nil {
			m.Commerce = map[string]MarketCustomization{}
		}
		if m.RateMode == "" {
			m.RateMode = "manual"
		}
		m.Inheritance = policyOf(m.policy, m.Primary)
		m.ParentID = ""
		if m.Primary {
			p := m
			primary = &p
		}
		if _, dup := byID[m.ID]; !dup {
			order = append(order, m.ID)
		}
		byID[m.ID] = m
	}
	for _, id := range order {
		m := byID[id]
		if m.Primary || len(m.Countries) == 0 {
			continue
		}
		var parents []row
		for _, pid := range order {
			if p := byID[pid]; !p.Primary && p.ID != m.ID && contains(p.Countries, m.Countries) && !contains(m.Countries, p.Countries) {
				parents = append(parents, p)
			}
		}
		slices.SortStableFunc(parents, specificFirst)
		if len(parents) > 0 {
			m.ParentID = parents[0].ID
			byID[id] = m
		}
	}
	resolved := map[string]row{}
	var visit func(id string, depth int) row
	visit = func(id string, depth int) row {
		if done, ok := resolved[id]; ok {
			return done
		}
		m := byID[id]
		parent := primary
		if m.ParentID != "" && depth < len(rows) {
			p := visit(m.ParentID, depth+1)
			parent = &p
		}
		if !m.Primary && parent != nil {
			if m.Inheritance.Currency == "inherit" {
				m.Currency, m.CurrencyDecimals, m.Rate, m.RateMode, m.Rounding = parent.Currency, parent.CurrencyDecimals, parent.Rate, parent.RateMode, parent.Rounding
				for _, key := range []string{"currency", "currency_decimals", "rate", "rounding"} {
					m.given[key] = parent.given[key]
				}
			}
			if m.Inheritance.DomainLanguage == "inherit" {
				m.Domain, m.Languages = parent.Domain, parent.Languages
				m.given["languages"] = parent.given["languages"]
			}
		}
		resolved[id] = m
		return m
	}
	out := make([]row, len(rows))
	for i, m := range rows {
		out[i] = visit(m.ID, 0)
	}
	return out
}

func index(rows []row) map[string]row {
	out := make(map[string]row, len(rows))
	for _, m := range rows {
		out[m.ID] = m
	}
	return out
}

// lineage is a market and its geographic ancestors, nearest first. Store default is nobody's parent_id.
func lineage(rows []row, id string) []string {
	byID := index(rows)
	var out []string
	for {
		m, ok := byID[id]
		if !ok || slices.Contains(out, id) {
			return out
		}
		out = append(out, id)
		id = m.ParentID
	}
}

// currencySource is the nearest market of the lineage whose currency is its own; "" when every one inherits.
func currencySource(rows []row, id string) string {
	byID := index(rows)
	for _, mid := range lineage(rows, id) {
		if byID[mid].Inheritance.Currency != "inherit" {
			return mid
		}
	}
	return ""
}

// shippingSource is shipping.md "Shipping source": walking up from a market, the first active market whose
// shipping is custom; Store default otherwise. An inactive custom ancestor is skipped.
func shippingSource(rows []row, id string) string {
	byID := index(rows)
	for _, mid := range lineage(rows, id) {
		if m := byID[mid]; m.Primary || (m.Active && m.Inheritance.Shipping == "custom") {
			return mid
		}
	}
	for _, m := range rows {
		if m.Primary {
			return m.ID
		}
	}
	return ""
}

// destinationMarkets is market-inheritance.md "Overlapping markets": every most specific active market
// covering the address, Store default included as an ordinary market, most specific first then by id;
// none when no active market covers it.
func destinationMarkets(rows []row, country, state string) []string {
	var matches []row
	for _, m := range rows {
		if m.Active && covers(m.Countries, country, state) {
			matches = append(matches, m)
		}
	}
	var minimal []row
	for _, m := range matches {
		if !slices.ContainsFunc(matches, func(o row) bool {
			return o.ID != m.ID && contains(m.Countries, o.Countries) && !contains(o.Countries, m.Countries)
		}) {
			minimal = append(minimal, m)
		}
	}
	slices.SortStableFunc(minimal, func(a, b row) int {
		if c := specificFirst(a, b); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	out := make([]string, len(minimal))
	for i, m := range minimal {
		out[i] = m.ID
	}
	return out
}

// shippingSources are the distinct shipping sources of an address's destination markets, in their order.
func shippingSources(rows []row, country, state string) []string {
	var out []string
	for _, id := range destinationMarkets(rows, country, state) {
		if source := shippingSource(rows, id); !slices.Contains(out, source) {
			out = append(out, source)
		}
	}
	return out
}

// storefrontID is the nearest storefront among a market and its ancestors, else Store default; "" for an
// unknown id. It expects resolved rows.
func storefrontID(rows []row, id string) string {
	byID := index(rows)
	if _, ok := byID[id]; !ok {
		return ""
	}
	for _, mid := range lineage(rows, id) {
		if byID[mid].storefront() {
			return mid
		}
	}
	for _, m := range rows {
		if m.Primary {
			return m.ID
		}
	}
	return ""
}

// coveredCountries is market-inheritance.md "Covered countries": the countries an active market lists, as
// a country or through one of its states, whose storefront is this one. A country's storefront is that of
// its destination market; a country only sub-region markets name belongs to their storefront.
func coveredCountries(rows []row, storefront string) []string {
	through := map[string]string{}
	var named []string
	for _, m := range rows {
		if !m.Active {
			continue
		}
		for _, c := range m.Countries {
			country, _ := region(c)
			if _, ok := through[country]; !ok {
				through[country] = m.ID
				named = append(named, country)
			}
		}
	}
	out := []string{}
	for _, country := range named {
		owner := through[country]
		if destinations := destinationMarkets(rows, country, ""); len(destinations) > 0 {
			owner = destinations[0]
		}
		if storefrontID(rows, owner) == storefront {
			out = append(out, country)
		}
	}
	return out
}
