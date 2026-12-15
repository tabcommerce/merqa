package markets

import (
	"encoding/json"
	"errors"
	"slices"
)

var ErrWithdrawalChoice = errors.New("choose an inherited or custom withdrawal setting; a new custom market needs withdrawal_enabled")

// storedFields are the keys of a stored market row (market-inheritance.md
// "Storage and delivery"); the rules refuse a row with any other key.
// Anything else a description carries (storefront, storefront_id) is derived
// and is never proposed or stored.
var storedFields = []string{"consent_mode", "confirmation_policies", "checkout_policies", "checkout_acknowledgements", "checkout_button", "withdrawal_enabled", "show_unit_price", "shipping_cost_text", "show_tax_shipping_notice", "show_delivery_time", "show_lowest_prior_price", "active", "commerce", "inheritance", "parent_id", "domain", "id", "name", "primary", "countries", "currency", "currency_decimals", "rate", "rate_mode", "price_adjustment_percent", "rounding", "languages"}

// basicFields are what every edition manages (market-inheritance.md "Editions").
var basicFields = []string{"consent_mode", "lowest_prior_price_source", "unit_price_source", "tax_shipping_notice_source", "delivery_time_source", "confirmation_policies", "checkout_policies", "checkout_acknowledgements", "checkout_button", "id", "name", "countries", "active", "primary", "withdrawal_enabled", "withdrawal_source", "show_unit_price", "shipping_cost_text", "show_tax_shipping_notice", "show_delivery_time", "show_lowest_prior_price"}

// shippingOnly is the policy of a market created without paid settings: it
// inherits every group from its storefront ancestor.
var shippingOnly = MarketInheritance{Currency: "inherit", Catalogs: "inherit", DomainLanguage: "inherit", Shipping: "inherit"}

// fields are the keys the request sets on a market.
func (in MarketInput) fields() (map[string]json.RawMessage, error) {
	if in.Countries == nil {
		in.Countries = []string{}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var out map[string]json.RawMessage
	return out, json.Unmarshal(raw, &out)
}

// paidFields names the request's settings outside basicFields.
func (in MarketInput) paidFields() ([]string, error) {
	fields, err := in.fields()
	if err != nil {
		return nil, err
	}
	var out []string
	for key := range fields {
		if !slices.Contains(basicFields, key) {
			out = append(out, key)
		}
	}
	slices.Sort(out)
	return out, nil
}

// merge writes each requested market onto its stored JSON, in request order.
// A stored market keeps its stored shipping policy. A new market without paid
// settings starts shipping-only; one with paid settings and no inheritance
// keeps the legacy default (all its own). proposed is the same markets
// decoded, for policy checks.
func merge(stored []map[string]json.RawMessage, in []MarketInput, described []Market) ([]json.RawMessage, []Market, error) {
	priorMarkets := make(map[string]Market, len(described))
	effective := make(map[string]bool, len(described))
	for _, m := range described {
		effective[m.ID] = m.WithdrawalEnabled
		priorMarkets[m.ID] = m
	}
	byID := map[string]map[string]json.RawMessage{}
	for _, m := range stored {
		var id string
		if json.Unmarshal(m["id"], &id) == nil {
			byID[id] = m
		}
	}
	payload := make([]json.RawMessage, 0, len(in))
	proposed := make([]Market, 0, len(in))
	for _, m := range in {
		fields, err := m.fields()
		if err != nil {
			return nil, nil, err
		}
		next := map[string]json.RawMessage{}
		if old, ok := byID[m.ID]; ok {
			for _, key := range storedFields {
				if value, ok := old[key]; ok {
					next[key] = value
				}
			}
		} else {
			next["primary"] = json.RawMessage(`false`)
			next["price_adjustment_percent"] = json.RawMessage(`0`)
			if paid, err := m.paidFields(); err != nil {
				return nil, nil, err
			} else if len(paid) == 0 {
				next["inheritance"], _ = json.Marshal(shippingOnly)
			}
		}
		prev, known := priorMarkets[m.ID]
		for _, d := range []struct {
			key, source string
			value       *bool
			effective   bool
		}{
			{"lowest_prior_price", m.LowestPriorPriceSource, m.ShowLowestPriorPrice, prev.EffectiveLowestPriorPrice},
			{"unit_price", m.UnitPriceSource, m.ShowUnitPrice, prev.EffectiveUnitPrice},
			{"tax_shipping_notice", m.TaxShippingNoticeSource, m.ShowTaxShippingNotice, prev.EffectiveTaxShippingNotice},
			{"delivery_time", m.DeliveryTimeSource, m.ShowDeliveryTime, prev.EffectiveDeliveryTime},
		} {
			key := "show_" + d.key
			delete(fields, d.key+"_source")
			switch d.source {
			case "inherit":
				delete(next, key)
				delete(fields, key)
			case "custom":
				if d.value == nil && known {
					fields[key], _ = json.Marshal(d.effective)
				}
				if d.value == nil && !known && next[key] == nil {
					return nil, nil, ErrDisclosureChoice
				}
			case "":
				if known && next[key] == nil && d.value != nil && *d.value == d.effective {
					delete(fields, key)
				}
			default:
				return nil, nil, ErrDisclosureChoice
			}
		}

		// Source is a write instruction. The normalized stored form is just an
		// optional boolean. A legacy full save may echo the old effective value
		// while editing countries, so compare against the pre-edit description.
		if m.ConsentMode == "auto" {
			delete(next, "consent_mode")
			delete(fields, "consent_mode")
		}
		previous, exists := effective[m.ID]
		delete(fields, "withdrawal_source")
		switch m.WithdrawalSource {
		case "inherit":
			delete(next, "withdrawal_enabled")
			delete(fields, "withdrawal_enabled")
		case "custom":
			if m.WithdrawalEnabled == nil {
				if !exists {
					return nil, nil, ErrWithdrawalChoice
				}
				fields["withdrawal_enabled"], _ = json.Marshal(previous)
			}
		case "":
			if exists && next["withdrawal_enabled"] == nil && m.WithdrawalEnabled != nil && *m.WithdrawalEnabled == previous {
				delete(fields, "withdrawal_enabled")
			}
		default:
			return nil, nil, ErrWithdrawalChoice
		}
		if p := m.CheckoutPolicies; p != nil && p.ShowSummary == nil && p.Links == nil && len(p.Introductions) == 0 {
			delete(next, "checkout_policies")
			delete(fields, "checkout_policies")
		}
		if p := m.ConfirmationPolicies; p != nil && len(p.Default) == 0 && len(p.Locales) == 0 {
			delete(next, "confirmation_policies")
			delete(fields, "confirmation_policies")
		}
		if b := m.CheckoutButton; b != nil && b.Enabled == nil && len(b.Labels) == 0 {
			delete(next, "checkout_button")
			delete(fields, "checkout_button")
		}
		for key, value := range fields {
			next[key] = value
		}
		if old, ok := byID[m.ID]; ok {
			// The shipping policy belongs to the shipping editor (set-policy): a
			// save never changes it, whatever the form still shows.
			if next["inheritance"], err = withStoredShipping(next["inheritance"], old); err != nil {
				return nil, nil, err
			}
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return nil, nil, err
		}
		var market Market
		if err := json.Unmarshal(raw, &market); err != nil {
			return nil, nil, err
		}
		payload = append(payload, raw)
		proposed = append(proposed, market)
	}
	return payload, proposed, nil
}

// withStoredShipping is a stored market's policy as a save proposes it: the
// requested (or stored) groups, with the shipping group as stored. A stored
// row without one follows its parent, and Store default has its own, as
// the rules read it. A row with no policy at all (a legacy market) stays so.
func withStoredShipping(policy json.RawMessage, stored map[string]json.RawMessage) (json.RawMessage, error) {
	groups := map[string]json.RawMessage{}
	if json.Unmarshal(policy, &groups) != nil || len(groups) == 0 {
		return policy, nil
	}
	var was struct {
		Shipping string `json:"shipping"`
	}
	_ = json.Unmarshal(stored["inheritance"], &was)
	var primary bool
	_ = json.Unmarshal(stored["primary"], &primary)
	switch {
	case primary:
		was.Shipping = "custom"
	case was.Shipping != "custom":
		was.Shipping = "inherit"
	}
	groups["shipping"], _ = json.Marshal(was.Shipping)
	return json.Marshal(groups)
}
