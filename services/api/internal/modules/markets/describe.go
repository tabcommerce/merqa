package markets

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/commerce"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/catalogstock"
	"tabcommerce.io/platform/payments"
)

// shop reads what the market rules need of the store's own settings.
func readShop(ctx context.Context, q *sqlc.Queries) (shop, error) {
	facts, err := q.NativeShopFacts(ctx)
	if err != nil {
		return shop{}, err
	}
	settings, err := q.MarketShopSettings(ctx)
	if err != nil {
		return shop{}, err
	}
	var methods []struct {
		ID, Title string
		Enabled   bool
	}
	if err := json.Unmarshal(settings.Payments, &methods); err != nil {
		return shop{}, err
	}
	offline := map[string]string{}
	for _, m := range methods {
		if m.Enabled {
			offline[m.ID+".enabled"] = "yes"
			offline[m.ID+".title"] = m.Title
		}
	}
	return shop{Currency: facts.Currency, Decimals: int(facts.PriceDecimals), Country: facts.BaseCountry, Locale: facts.Locale,
		Taxes: settingsGroup(settings.Taxes), Checkout: settingsGroup(settings.Checkout), Payments: offline, Providers: settings.Providers}, nil
}

// settingsGroup is a settings group's text values (commerce.store_settings.checkout_settings).
func settingsGroup(raw []byte) map[string]string {
	var values map[string]json.RawMessage
	_ = json.Unmarshal(raw, &values)
	out := make(map[string]string, len(values))
	for key, value := range values {
		var text string
		if json.Unmarshal(value, &text) == nil {
			out[key] = text
		}
	}
	return out
}

// describe is what Admin reads of a list: the rows with the values in effect and what a read derives
// (market-inheritance.md "Storefront markets and destinations"), and the store's commerce options, payment
// methods, FX status, currency, language and picker options.
func (s shop) describe(stored []row, fx json.RawMessage, now time.Time) MarketSettings {
	rows := resolve(s.withShopMoney(stored))
	b := newBook(rows)
	out := MarketSettings{CommerceOptions: s.commerceOptions(), Gateways: s.gateways(), FX: s.fxStatus(rows, fx, now), ShopCurrency: s.Currency, SourceLocale: s.Locale,
		Markets: make([]Market, 0, len(rows)), Conflicts: []string{}, Options: pickerOptions(rows)}
	withCH := append(slices.Clone(eea), "CH")
	for _, m := range rows {
		active, storefront, inheritance := m.Active, m.storefront(), m.Inheritance
		consent := "legacy"
		if b.consentRequired(m) {
			consent = "required"
		}
		shown := Market{
			ConsentMode: m.ConsentMode, EffectiveConsentMode: consent,
			ConfirmationPolicies: m.ConfirmationPolicies, EffectiveConfirmationPolicies: b.confirmationPolicies(m),
			CheckoutPolicies: m.CheckoutPolicies, EffectiveCheckoutPolicies: b.checkoutPolicies(m),
			CheckoutAcknowledgements: m.CheckoutAcknowledgements, CheckoutButton: m.CheckoutButton, EffectiveCheckoutButton: b.checkoutButton(m),
			ShippingCostText: m.ShippingCostText, WithdrawalSource: "inherit",
			ShowUnitPrice: m.ShowUnitPrice, ShowTaxShippingNotice: m.ShowTaxShippingNotice, ShowDeliveryTime: m.ShowDeliveryTime, ShowLowestPriorPrice: m.ShowLowestPriorPrice,
			EffectiveUnitPrice:         b.regional(m, func(r row) *bool { return r.ShowUnitPrice }, withCH),
			EffectiveTaxShippingNotice: b.regional(m, func(r row) *bool { return r.ShowTaxShippingNotice }, withCH),
			EffectiveDeliveryTime:      b.regional(m, func(r row) *bool { return r.ShowDeliveryTime }, withCH),
			EffectiveLowestPriorPrice:  b.regional(m, func(r row) *bool { return r.ShowLowestPriorPrice }, eea),
			WithdrawalEnabled:          b.regional(m, func(r row) *bool { return r.WithdrawalEnabled }, eea),
			Active:                     &active, Commerce: &MarketCommerce{}, Inheritance: &inheritance, ParentID: m.ParentID, Domain: m.Domain, RateMode: m.RateMode,
			ID: m.ID, Name: m.Name, Primary: m.Primary, Countries: m.Countries, Currency: m.Currency, CurrencyDecimals: m.CurrencyDecimals, Rate: m.Rate,
			PriceAdjustmentPercent: m.PriceAdjustmentPercent, Rounding: m.Rounding, Languages: m.Languages,
			Storefront: &storefront, StorefrontID: b.storefrontOf(m.ID),
		}
		// The stored row distinguishes an explicit false from a missing choice.
		if m.WithdrawalEnabled != nil {
			shown.WithdrawalSource = "custom"
		}
		if shown.Countries == nil {
			shown.Countries = []string{}
		}
		for id, group := range m.Commerce {
			if group.Values == nil {
				group.Values = map[string]string{}
			}
			switch id {
			case "taxes":
				shown.Commerce.Taxes = &group
			case "checkout":
				shown.Commerce.Checkout = &group
			}
		}
		out.Markets = append(out.Markets, shown)
	}
	return out
}

// commerceOptions are the settings a market may customize, with the store's own values.
func (s shop) commerceOptions() []MarketCommerceGroup {
	out := make([]MarketCommerceGroup, 0, len(commerceGroups))
	for _, group := range commerceGroups {
		values := s.Taxes
		if group.ID == "checkout" {
			values = s.Checkout
		}
		choices := make([]commerce.Choice, 0, len(group.Choices))
		for _, c := range group.Choices {
			choices = append(choices, commerce.Choice{Value: c[0], Label: c[1]})
		}
		fields := make([]commerce.Field, 0, len(group.Fields))
		for _, f := range group.Fields {
			value := f[2]
			if group.ID == "taxes" && catalogstock.EUCountry(s.Country) {
				value = "incl"
			}
			if set := values[f[0]]; set != "" {
				value = set
			}
			fields = append(fields, commerce.Field{ID: f[0], Label: f[1], Type: "choice", Choices: choices, Value: value})
		}
		out = append(out, MarketCommerceGroup{ID: group.ID, Label: group.Label, Fields: fields})
	}
	return out
}

// gateways are the store's payment methods and what is known of the currencies they take: an offline
// method takes the order's currency; a provider's currencies depend on the merchant's account with it.
func (s shop) gateways() []GatewayCurrencies {
	out := []GatewayCurrencies{}
	for _, method := range [][2]string{{"bacs", "Bank transfer"}, {"cod", "Cash on delivery"}, {"cheque", "Check payments"}} {
		if s.Payments[method[0]+".enabled"] != "yes" {
			continue
		}
		title := strings.TrimSpace(s.Payments[method[0]+".title"])
		if title == "" {
			title = method[1]
		}
		out = append(out, GatewayCurrencies{ID: method[0], Title: title, Status: "any", Currencies: []string{}, Conditional: []string{}, Message: "Offline payment uses the order currency."})
	}
	for _, provider := range s.Providers {
		title := map[string]string{"stripe": "Stripe", "paypal": "PayPal"}[provider]
		if title == "" {
			title = provider
		}
		currencies := payments.SupportedCurrencies(provider)
		decimals := make(map[string]int, len(currencies))
		for _, c := range currencies {
			decimals[c] = 2
		}
		if slices.Contains(currencies, "JPY") {
			decimals["JPY"] = 0
		}
		out = append(out, GatewayCurrencies{ID: provider, Title: title, Status: "known", Currencies: currencies, Decimals: decimals, Conditional: []string{}})
	}
	return out
}

// fxStatus is the rate provenance of every automatic market (markets-automation.md): its currency source's
// stored state while it still describes the shop currency and the market's, pending otherwise; a current
// rate older than a week is stale.
func (s shop) fxStatus(rows []row, stored json.RawMessage, now time.Time) map[string]FXState {
	var entries map[string]map[string]any
	_ = json.Unmarshal(stored, &entries)
	out := map[string]FXState{}
	for _, m := range rows {
		if m.RateMode != "automatic" {
			continue
		}
		state := FXState{Status: "pending"}
		if entry := entries[currencySource(rows, m.ID)]; len(entry) > 0 {
			base, _ := entry["base"].(string)
			quote, _ := entry["currency"].(string)
			if (base == "" || base == s.Currency) && (quote == "" || quote == m.Currency) {
				raw, _ := json.Marshal(entry)
				var kept FXState
				if json.Unmarshal(raw, &kept) == nil {
					state = kept
				}
				if state.Status == "current" && state.Date < now.UTC().AddDate(0, 0, -7).Format(time.DateOnly) {
					state.Status = "stale"
				}
			}
		}
		out[m.ID] = state
	}
	return out
}

// inertScopes lists the discounts scoped to a market that is not a storefront, where the scope has no
// effect (shipping.md "Inert scopes"): one per market and discount, at most 100.
func (s *Service) inertScopes(ctx context.Context, q *sqlc.Queries, store uuid.UUID, markets []Market) ([]InertScope, error) {
	inert := map[string]bool{}
	for _, m := range markets {
		if !m.Primary && (m.Storefront == nil || !*m.Storefront) {
			inert[m.ID] = true
		}
	}
	if len(inert) == 0 {
		return nil, nil
	}
	discounts, err := q.MarketScopedDiscounts(ctx)
	if err != nil {
		return nil, err
	}
	var out []InertScope
	for _, d := range discounts {
		for _, id := range d.MarketIds {
			if inert[id] && len(out) < 100 {
				out = append(out, InertScope{MarketID: id, Kind: "discount", ID: d.ID, Name: d.Name})
			}
		}
	}
	return out, nil
}
