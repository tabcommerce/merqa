package markets

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/domain/commerce/catalogstock"
)

// shop is what the market rules read of the store itself (its own settings in PostgreSQL).
type shop struct {
	Currency string
	Decimals int
	Country  string // the home country; "" until the merchant sets one
	Locale   string // the language the store is written in
	// Taxes, Checkout and Payments are the settings groups markets customize or report on.
	Taxes, Checkout, Payments map[string]string
	// Providers are the payment providers the store is connected to and can charge with.
	Providers []string
}

// derivedFields are what a read adds to a row; a client may echo them back, and they are never stored.
// Market locations were removed (shipping.md 2026-11-24): an older row still carrying them is not refused.
var derivedFields = []string{"effective_consent_mode", "effective_confirmation_policies", "effective_checkout_policies", "effective_checkout_button", "effective_unit_price", "effective_tax_shipping_notice", "effective_delivery_time", "effective_lowest_prior_price", "storefront", "storefront_id", "location_ids", "withdrawal_source"}

// requiredFields are the keys every stored row has.
var requiredFields = []string{"active", "commerce", "inheritance", "parent_id", "domain", "id", "name", "primary", "countries", "currency", "currency_decimals", "rate", "rate_mode", "price_adjustment_percent", "rounding", "languages"}

var (
	marketID     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	marketDomain = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*$`)
	marketRate   = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,10})?$`)
	marketLocale = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)
)

// reservedSegments are the first path segments the storefront routes itself (domain/storefront.ParseRoute
// and the platform's own prefixes): a market id or language segment equal to one would shadow it.
var reservedSegments = []string{"products", "collections", "pages", "blogs", "account", "policies", "search", "cart", "checkout", "checkouts", "withdrawal", "feed", "api", "wp-json", "wp-admin", "assets", "__merqa"}

// bad is a list the market rules refuse, with the status and code such a refusal has always had.
func bad(message string) error {
	return &adminerr.Error{Status: 400, Code: "merqa_bad_request", Message: message}
}

func expectedFields(position int) string {
	return fmt.Sprintf("Market %d: expected exactly %s.", position+1, strings.Join(requiredFields, ", "))
}

// decodeRows reads market rows as written (stored or proposed), remembering which keys each carried. It
// answers the problem with the first row that is not a market row.
func decodeRows(raw json.RawMessage) ([]row, string) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, "Between 1 and 50 markets."
	}
	out := make([]row, 0, len(items))
	for i, item := range items {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(item, &keys); err != nil || keys == nil {
			return nil, "Invalid market identity or countries."
		}
		for _, key := range derivedFields {
			delete(keys, key)
		}
		m := row{given: map[string]bool{}}
		for key, value := range keys {
			if !slices.Contains(storedFields, key) {
				return nil, expectedFields(i)
			}
			if !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				m.given[key] = true
			}
		}
		if m.given["inheritance"] {
			var written map[string]json.RawMessage
			if err := json.Unmarshal(keys["inheritance"], &written); err != nil {
				return nil, "Provide the complete inheritance policy."
			}
			delete(written, "locations")
			m.policy = make(map[string]string, len(written))
			for group, value := range written {
				var mode string
				if err := json.Unmarshal(value, &mode); err != nil {
					return nil, fmt.Sprintf("Market %d: inheritance is an object of strings.", i+1)
				}
				m.policy[group] = mode
			}
		}
		delete(keys, "inheritance")
		// A list is how an empty object was once written.
		if bytes.Equal(bytes.TrimSpace(keys["commerce"]), []byte("[]")) {
			keys["commerce"] = json.RawMessage(`{}`)
		}
		plain, err := json.Marshal(keys)
		if err != nil {
			return nil, expectedFields(i)
		}
		if err := json.Unmarshal(plain, &m); err != nil {
			return nil, expectedFields(i)
		}
		out = append(out, m)
	}
	return out, ""
}

// withShopMoney gives Store default the shop's money: its currency is the store's, whatever a row says.
func (s shop) withShopMoney(rows []row) []row {
	out := slices.Clone(rows)
	for i, m := range out {
		if !m.Primary {
			continue
		}
		m.given = maps.Clone(m.given)
		m.Currency, m.CurrencyDecimals, m.Rate, m.RateMode, m.PriceAdjustmentPercent, m.Rounding = s.Currency, s.Decimals, "1", "manual", 0, "none"
		for _, key := range []string{"currency", "currency_decimals", "rate", "rate_mode", "price_adjustment_percent", "rounding"} {
			m.given[key] = true
		}
		out[i] = m
	}
	return out
}

// defaultRows is the list of a store that never saved one: Store default alone, selling in the shop's home
// country, currency and language (market-inheritance.md "Default markets").
func (s shop) defaultRows() []row {
	m := row{ID: "primary", Name: "Primary", Primary: true, Active: true, Countries: []string{}, Commerce: map[string]MarketCustomization{},
		Currency: s.Currency, CurrencyDecimals: s.Decimals, Rate: "1", RateMode: "manual", Rounding: "none", Languages: []string{s.Locale}, given: map[string]bool{}}
	if s.Country != "" {
		m.ID, m.Name, m.Countries = strings.ToLower(s.Country), s.Country, []string{s.Country}
		if name := localizedCountry(s.Country, s.Locale); name != "" {
			m.Name = name
		}
	}
	for _, key := range requiredFields {
		m.given[key] = true
	}
	delete(m.given, "inheritance")
	return []row{m}
}

// stored reads a stored document's rows; a store without one has the default rows.
func (s shop) stored(raw json.RawMessage) ([]row, error) {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || string(trimmed) == "null" || string(trimmed) == "[]" {
		return s.defaultRows(), nil
	}
	rows, problem := decodeRows(raw)
	if problem != "" {
		return nil, bad("previous is the stored market list.")
	}
	return rows, nil
}

// segment is the URL segment of a market's language: the language, or the whole locale when the market
// has two locales of that language.
func segment(m row, locale string) string {
	language, _, _ := strings.Cut(strings.ToLower(locale), "_")
	same := 0
	for _, l := range m.Languages {
		if base, _, _ := strings.Cut(strings.ToLower(l), "_"); base == language {
			same++
		}
	}
	if same > 1 {
		return strings.ReplaceAll(strings.ToLower(locale), "_", "-")
	}
	return language
}

// pathSegments are the URL segments a list claims: Store default's other languages, and every other
// market's id.
func pathSegments(rows []row) []string {
	var out []string
	for _, m := range rows {
		if !m.Primary {
			out = append(out, m.ID)
			continue
		}
		for _, locale := range m.Languages[min(1, len(m.Languages)):] {
			out = append(out, segment(m, locale))
		}
	}
	return out
}

// checked is the rules' answer to a proposed list replacing a stored one: the normalized rows and adjusted
// FX provenance to store, or the refusal. Content handles live below /pages and /blogs.
func (s shop) checked(proposed, previous, fx json.RawMessage) ([]row, map[string]json.RawMessage, error) {
	before, err := s.stored(previous)
	if err != nil {
		return nil, nil, err
	}
	// Store default's money is the shop's in both lists, before any rule reads it. Markets that inherit
	// their currency take it when the list is resolved.
	current := index(resolve(s.withShopMoney(before)))
	rows, problem := decodeRows(proposed)
	if problem != "" {
		return nil, nil, bad(problem)
	}
	rows = s.withShopMoney(rows)
	for i, m := range rows {
		old, ok := current[m.ID]
		if !ok || !m.given["id"] {
			continue
		}
		if !m.given["inheritance"] {
			m.policy = map[string]string{"currency": old.Inheritance.Currency, "catalogs": old.Inheritance.Catalogs, "domain_language": old.Inheritance.DomainLanguage, "shipping": old.Inheritance.Shipping}
			m.given["inheritance"] = true
		} else if _, written := m.policy["shipping"]; !written {
			// A partial policy keeps the stored shipping policy: the shipping editor owns it.
			m.policy["shipping"] = old.Inheritance.Shipping
		}
		if !m.given["active"] {
			m.Active, m.given["active"] = old.Active, true
		}
		if !m.given["commerce"] {
			m.Commerce, m.given["commerce"] = old.Commerce, true
		}
		rows[i] = m
	}
	rows, err = s.validate(rows)
	if err != nil {
		return nil, nil, err
	}
	// Set regional defaults only when the merchant creates a storefront market.
	for i, m := range rows {
		_, existing := current[m.ID]
		_, configured := m.Commerce["taxes"]
		if existing || configured || m.Primary || m.shippingOnly() || len(m.Countries) == 0 || slices.ContainsFunc(m.Countries, func(c string) bool { return !catalogstock.EUCountry(c) }) {
			continue
		}
		if rows[i].Commerce == nil {
			rows[i].Commerce = map[string]MarketCustomization{}
		}
		rows[i].Commerce["taxes"] = MarketCustomization{Source: "custom", Values: map[string]string{"display_cart": "incl", "display_shop": "incl"}}
	}
	// URL prefixes must not shadow storefront paths.
	for _, claimed := range pathSegments(rows) {
		if slices.Contains(reservedSegments, claimed) {
			return nil, nil, bad(claimed + " is already a storefront path; choose another market id or language.")
		}
	}
	provenance := map[string]json.RawMessage{}
	_ = json.Unmarshal(fx, &provenance)
	kept := map[string]json.RawMessage{}
	for _, m := range rows {
		old, ok := current[m.ID]
		if ok && m.Inheritance.Currency == "custom" && m.RateMode == "automatic" && old.RateMode == "automatic" && m.Currency == old.Currency && m.Rate != old.Rate {
			return nil, nil, bad("Switch to manual to change an automatic rate.")
		}
		if entry, has := provenance[m.ID]; has && ok && m.RateMode == "automatic" && old.RateMode == m.RateMode && old.Currency == m.Currency {
			kept[m.ID] = entry
		}
	}
	return rows, kept, nil
}

// validate checks a proposed list against the market rules and answers the rows to store.
func (s shop) validate(rows []row) ([]row, error) {
	if len(rows) < 1 || len(rows) > 50 {
		return nil, bad("Between 1 and 50 markets.")
	}
	if problem := hierarchyProblem(rows); problem != "" {
		return nil, bad(problem)
	}
	rows = resolve(rows)
	ids, domains := map[string]bool{}, map[string]bool{}
	primaries := 0
	out := make([]row, 0, len(rows))
	for i, m := range rows {
		where := "Market " + strconv.Itoa(i+1)
		for _, key := range []string{"id", "name", "primary", "countries", "currency", "currency_decimals", "rate", "price_adjustment_percent", "rounding", "languages"} {
			if !m.given[key] {
				return nil, bad(expectedFields(i))
			}
		}
		owns := m.Inheritance.DomainLanguage != "inherit"
		if len(m.Domain) > 253 || (m.Domain != "" && (!marketDomain.MatchString(m.Domain) || (owns && domains[m.Domain]))) {
			return nil, bad(where + ": domain must be a unique lowercase public hostname.")
		}
		if m.Domain != "" && owns {
			domains[m.Domain] = true
		}
		if !marketID.MatchString(m.ID) || ids[m.ID] {
			return nil, bad(where + ": id must be unique, lower case letters, digits and dashes.")
		}
		ids[m.ID] = true
		if strings.TrimSpace(m.Name) == "" || utf8.RuneCountInString(m.Name) > 80 {
			return nil, bad(where + ": name is required, at most 80 characters.")
		}
		if m.Primary && !m.Active {
			return nil, bad("Store default must remain active.")
		}
		if problem := commerceProblem(m); problem != "" {
			return nil, bad(problem)
		}
		if m.Primary {
			primaries++
		}
		if len(m.Countries) > 250 {
			return nil, bad(where + ": countries must be a list.")
		}
		// Members are countries, or the states of a country the platform lists (market-inheritance.md "Sub-region markets").
		for _, code := range m.Countries {
			country, state := region(code)
			quoted, _ := json.Marshal(code)
			if countryName(country) == "" {
				return nil, bad(where + ": unknown country " + string(quoted) + ".")
			}
			if state != "" && !knownState(country, state) {
				return nil, bad(where + ": unknown state or province " + string(quoted) + ".")
			}
		}
		if !knownCurrency(m.Currency) {
			return nil, bad(where + ": unknown currency.")
		}
		if m.CurrencyDecimals < 0 || m.CurrencyDecimals > 4 {
			return nil, bad(where + ": currency_decimals is 0 to 4.")
		}
		if m.RateMode != "manual" && m.RateMode != "automatic" {
			return nil, bad(where + ": invalid rate mode.")
		}
		if rate, err := strconv.ParseFloat(m.Rate, 64); !marketRate.MatchString(m.Rate) || err != nil || rate <= 0 {
			return nil, bad(where + ": rate is a positive decimal string.")
		}
		if m.PriceAdjustmentPercent < -50 || m.PriceAdjustmentPercent > 100 {
			return nil, bad(where + ": price_adjustment_percent is -50 to 100.")
		}
		if !slices.Contains([]string{"none", "whole", "x99"}, m.Rounding) || (m.Rounding == "x99" && m.CurrencyDecimals < 2) {
			return nil, bad(where + ": rounding is none, whole or x99 (x99 needs 2 or more decimals).")
		}
		distinct := slices.Clone(m.Languages)
		slices.Sort(distinct)
		if len(m.Languages) < 1 || len(m.Languages) > 10 || len(slices.Compact(distinct)) != len(m.Languages) {
			return nil, bad(where + ": 1 to 10 distinct languages.")
		}
		for _, locale := range m.Languages {
			if !marketLocale.MatchString(locale) {
				return nil, bad(where + ": languages are locales such as fr_FR.")
			}
		}
		if m.Active && !m.storefront() && (m.ConfirmationPolicies != nil || m.CheckoutPolicies != nil || m.CheckoutButton != nil || len(m.CheckoutAcknowledgements) > 0) {
			return nil, bad(where + ": configure checkout on the market that owns this storefront.")
		}
		switch {
		case m.CheckoutPolicies != nil && !validPolicies(*m.CheckoutPolicies):
			return nil, bad(where + ": invalid checkout policies.")
		case m.ConfirmationPolicies != nil && !validConfirmation(*m.ConfirmationPolicies):
			return nil, bad(where + ": invalid confirmation policies.")
		case !validBoxes(m.CheckoutAcknowledgements):
			return nil, bad(where + ": invalid checkout acknowledgements.")
		case m.CheckoutButton != nil && !validButton(*m.CheckoutButton):
			return nil, bad(where + ": invalid checkout button settings.")
		case !validShippingText(m.ShippingCostText):
			return nil, bad(where + ": invalid shipping cost text.")
		case m.ConsentMode != "" && m.ConsentMode != "legacy" && m.ConsentMode != "required":
			return nil, bad(where + ": invalid consent mode.")
		}
		out = append(out, normalized(m))
	}
	if primaries != 1 {
		return nil, bad("Exactly one market is primary.")
	}
	return out, nil
}

// normalized is a checked row as it is stored: empty optional settings are left out, and a withdrawal
// choice names its source for the Storefront's directory.
func normalized(m row) row {
	if p := m.ConfirmationPolicies; p != nil {
		locales := map[string]map[string]string{}
		for locale, modes := range p.Locales {
			if len(modes) > 0 {
				locales[locale] = modes
			}
		}
		if len(p.Default) == 0 && len(locales) == 0 {
			m.ConfirmationPolicies = nil
		} else {
			m.ConfirmationPolicies = &ConfirmationPolicies{Default: p.Default, Locales: locales}
		}
	}
	if p := m.CheckoutPolicies; p != nil && p.ShowSummary == nil && p.Links == nil && len(p.Introductions) == 0 {
		m.CheckoutPolicies = nil
	}
	if b := m.CheckoutButton; b != nil && b.Enabled == nil && len(b.Labels) == 0 {
		m.CheckoutButton = nil
	}
	m.WithdrawalSource = ""
	if m.WithdrawalEnabled != nil {
		m.WithdrawalSource = "custom"
	}
	if m.Countries == nil {
		m.Countries = []string{}
	}
	return m
}

type commerceGroup struct {
	ID, Label string
	Choices   [][2]string // value, label
	Fields    [][3]string // id, label, default
}

// commerceGroups are the settings a market may customize (market-inheritance.md "Commercial settings and
// activation"): each group's label, choices and fields with the store setting's default.
var commerceGroups = []commerceGroup{
	{"taxes", "Duties and taxes", [][2]string{{"incl", "Including tax"}, {"excl", "Excluding tax"}},
		[][3]string{{"display_shop", "Storefront price display", "excl"}, {"display_cart", "Cart price display", "excl"}}},
	{"checkout", "Checkout and accounts", [][2]string{{"yes", "Enabled"}, {"no", "Disabled"}},
		[][3]string{{"guest", "Guest checkout", "yes"}, {"registration_account", "Create account on account page", "no"}}},
}

// commerceProblem says why a market's commerce customizations are not valid, or "".
func commerceProblem(m row) string {
	for id, rule := range m.Commerce {
		i := slices.IndexFunc(commerceGroups, func(g commerceGroup) bool { return g.ID == id })
		if i < 0 {
			return "Unknown market customization group."
		}
		if rule.Source != "inherit" && rule.Source != "custom" {
			return "Invalid market customization."
		}
		if m.Primary && rule.Source == "custom" {
			return "Edit store defaults from Settings."
		}
		group := commerceGroups[i]
		for key, value := range rule.Values {
			if !slices.ContainsFunc(group.Fields, func(f [3]string) bool { return f[0] == key }) ||
				!slices.ContainsFunc(group.Choices, func(c [2]string) bool { return c[0] == value }) {
				return "Unknown market setting or value."
			}
		}
	}
	return ""
}
