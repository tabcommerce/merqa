package markets

import (
	core "tabcommerce.io/api/internal/http/routes/commerce"
	module "tabcommerce.io/api/internal/modules/markets"
)

type MarketCustomization struct {
	Source string            `json:"source" enum:"inherit,custom"`
	Values map[string]string `json:"values" maxProperties:"50"`
}

// MarketCommerce is a market's customizations of store settings; policies
// and payment methods are store-wide, so no other group exists.
type MarketCommerce struct {
	Taxes    *MarketCustomization `json:"taxes,omitempty" doc:"Duties and taxes: display_shop, display_cart (incl|excl)"`
	Checkout *MarketCustomization `json:"checkout,omitempty" doc:"Checkout and accounts: guest, registration_account (yes|no)"`
}

type MarketCommerceGroup struct {
	ID     string               `json:"id" enum:"taxes,checkout"`
	Label  string               `json:"label"`
	Fields []core.CommerceField `json:"fields"`
}
type Market struct {
	LowestPriorPriceSource        string                                     `json:"lowest_prior_price_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	UnitPriceSource               string                                     `json:"unit_price_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	TaxShippingNoticeSource       string                                     `json:"tax_shipping_notice_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	DeliveryTimeSource            string                                     `json:"delivery_time_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	ConsentMode                   string                                     `json:"consent_mode,omitempty" enum:"required,legacy"`
	EffectiveConsentMode          string                                     `json:"effective_consent_mode" enum:"required,legacy"`
	ConfirmationPolicies          *module.ConfirmationPolicies               `json:"confirmation_policies,omitempty"`
	EffectiveConfirmationPolicies *module.ConfirmationPolicies               `json:"effective_confirmation_policies,omitempty"`
	CheckoutPolicies              *module.CheckoutPolicies                   `json:"checkout_policies,omitempty"`
	EffectiveCheckoutPolicies     *module.CheckoutPolicies                   `json:"effective_checkout_policies,omitempty"`
	CheckoutAcknowledgements      []module.CheckoutAcknowledgementDefinition `json:"checkout_acknowledgements,omitempty" maxItems:"10"`
	CheckoutButton                *module.CheckoutButton                     `json:"checkout_button,omitempty"`
	EffectiveCheckoutButton       *module.CheckoutButton                     `json:"effective_checkout_button,omitempty" doc:"Resolved for display only. Ignored on write."`
	ShippingCostText              map[string]string                          `json:"shipping_cost_text,omitempty" maxProperties:"10" doc:"Plain-text shipping charges or thresholds for each storefront language"`
	WithdrawalSource              string                                     `json:"withdrawal_source" enum:"inherit,custom" doc:"Geographic default or merchant override"`
	ShowUnitPrice                 *bool                                      `json:"show_unit_price,omitempty" doc:"Explicit override for the storefront unit price disclosure"`
	ShowTaxShippingNotice         *bool                                      `json:"show_tax_shipping_notice,omitempty" doc:"Explicit override for the storefront tax shipping notice disclosure"`
	ShowDeliveryTime              *bool                                      `json:"show_delivery_time,omitempty" doc:"Explicit override for the storefront delivery time disclosure"`
	ShowLowestPriorPrice          *bool                                      `json:"show_lowest_prior_price,omitempty" doc:"Explicit override for the storefront prior-price disclosure"`
	EffectiveUnitPrice            bool                                       `json:"effective_unit_price" doc:"Whether this market displays the unit price"`
	EffectiveTaxShippingNotice    bool                                       `json:"effective_tax_shipping_notice" doc:"Whether this market displays the tax shipping notice"`
	EffectiveDeliveryTime         bool                                       `json:"effective_delivery_time" doc:"Whether this market displays the delivery time"`
	EffectiveLowestPriorPrice     bool                                       `json:"effective_lowest_prior_price" doc:"Whether this market displays the prior selling price"`
	WithdrawalEnabled             bool                                       `json:"withdrawal_enabled"`
	Active                        *bool                                      `json:"active,omitempty"`
	Commerce                      *MarketCommerce                            `json:"commerce,omitempty"`
	Inheritance                   *module.MarketInheritance                  `json:"inheritance,omitempty"`
	ParentID                      string                                     `json:"parent_id,omitempty"`
	Domain                        string                                     `json:"domain,omitempty" maxLength:"253"`
	RateMode                      string                                     `json:"rate_mode,omitempty" enum:"manual,automatic"`
	ID                            string                                     `json:"id" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	Name                          string                                     `json:"name" minLength:"1" maxLength:"80"`
	Primary                       bool                                       `json:"primary"`
	Countries                     []string                                   `json:"countries" maxItems:"250" uniqueItems:"true" doc:"Members: ISO 3166 country codes (CC) or states/provinces (CC:SS); a non-primary market with a state is a sub-region market"`
	Currency                      string                                     `json:"currency" pattern:"^[A-Z]{3}$"`
	CurrencyDecimals              int                                        `json:"currency_decimals" minimum:"0" maximum:"4"`
	Rate                          string                                     `json:"rate" pattern:"^[0-9]{1,9}(\\.[0-9]{1,10})?$" doc:"Market currency per one unit of the shop currency"`
	PriceAdjustmentPercent        float64                                    `json:"price_adjustment_percent" minimum:"-50" maximum:"100"`
	Rounding                      string                                     `json:"rounding" enum:"none,whole,x99"`
	Languages                     []string                                   `json:"languages" minItems:"1" maxItems:"10" uniqueItems:"true" doc:"Locales such as fr_FR; the first is the market default"`
	Storefront                    *bool                                      `json:"storefront,omitempty" doc:"The market has its own storefront: the primary market, or one with its own currency, catalogs or domain and languages. Shipping-only markets are false"`
	StorefrontID                  string                                     `json:"storefront_id,omitempty" doc:"The storefront market serving this market: itself, or its nearest storefront ancestor"`
}

// MarketInput is one market of a save. Fields left out keep their stored
// values; a new market without paid settings starts shipping-only.
type MarketInput struct {
	LowestPriorPriceSource        string                                      `json:"lowest_prior_price_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	UnitPriceSource               string                                      `json:"unit_price_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	TaxShippingNoticeSource       string                                      `json:"tax_shipping_notice_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	DeliveryTimeSource            string                                      `json:"delivery_time_source,omitempty" enum:"inherit,custom" doc:"Regional default or explicit merchant choice"`
	EffectiveConsentMode          string                                      `json:"effective_consent_mode,omitempty" doc:"Readback only; ignored when saving"`
	ConsentMode                   string                                      `json:"consent_mode,omitempty" enum:"auto,required,legacy"`
	EffectiveUnitPrice            *bool                                       `json:"effective_unit_price,omitempty" doc:"Resolved for display only. Ignored on write."`
	EffectiveTaxShippingNotice    *bool                                       `json:"effective_tax_shipping_notice,omitempty" doc:"Resolved for display only. Ignored on write."`
	EffectiveDeliveryTime         *bool                                       `json:"effective_delivery_time,omitempty" doc:"Resolved for display only. Ignored on write."`
	EffectiveLowestPriorPrice     *bool                                       `json:"effective_lowest_prior_price,omitempty" doc:"Resolved for display only. Ignored on write."`
	ConfirmationPolicies          *module.ConfirmationPolicies                `json:"confirmation_policies,omitempty"`
	EffectiveConfirmationPolicies *module.ConfirmationPolicies                `json:"effective_confirmation_policies,omitempty"`
	CheckoutPolicies              *module.CheckoutPolicies                    `json:"checkout_policies,omitempty"`
	EffectiveCheckoutPolicies     *module.CheckoutPolicies                    `json:"effective_checkout_policies,omitempty"`
	CheckoutAcknowledgements      *[]module.CheckoutAcknowledgementDefinition `json:"checkout_acknowledgements,omitempty" maxItems:"10"`
	CheckoutButton                *module.CheckoutButton                      `json:"checkout_button,omitempty"`
	EffectiveCheckoutButton       *module.CheckoutButton                      `json:"effective_checkout_button,omitempty" doc:"Resolved for display only. Ignored on write."`
	ShippingCostText              *map[string]string                          `json:"shipping_cost_text,omitempty" maxProperties:"10" doc:"Plain-text shipping charges or thresholds for each storefront language"`
	WithdrawalSource              string                                      `json:"withdrawal_source,omitempty" enum:"inherit,custom" doc:"inherit clears the choice; custom pins withdrawal_enabled or the existing effective value"`
	ShowUnitPrice                 *bool                                       `json:"show_unit_price,omitempty" doc:"Explicit override for the storefront unit price disclosure"`
	ShowTaxShippingNotice         *bool                                       `json:"show_tax_shipping_notice,omitempty" doc:"Explicit override for the storefront tax shipping notice disclosure"`
	ShowDeliveryTime              *bool                                       `json:"show_delivery_time,omitempty" doc:"Explicit override for the storefront delivery time disclosure"`
	ShowLowestPriorPrice          *bool                                       `json:"show_lowest_prior_price,omitempty" doc:"Explicit override for the storefront prior-price disclosure"`
	WithdrawalEnabled             *bool                                       `json:"withdrawal_enabled,omitempty"`
	ID                            string                                      `json:"id" pattern:"^[a-z][a-z0-9-]{0,31}$"`
	Name                          string                                      `json:"name" minLength:"1" maxLength:"80"`
	Countries                     []string                                    `json:"countries" maxItems:"250" uniqueItems:"true" doc:"Members: ISO 3166 country codes (CC) or states/provinces (CC:SS); a non-primary market with a state is a sub-region market"`
	Active                        *bool                                       `json:"active,omitempty"`
	Primary                       *bool                                       `json:"primary,omitempty"`
	ParentID                      string                                      `json:"parent_id,omitempty" doc:"Read-only, derived from countries; ignored"`
	Storefront                    *bool                                       `json:"storefront,omitempty" doc:"Read-only; ignored"`
	StorefrontID                  string                                      `json:"storefront_id,omitempty" doc:"Read-only; ignored"`
	Inheritance                   *module.MarketInheritance                   `json:"inheritance,omitempty"`
	Commerce                      *MarketCommerce                             `json:"commerce,omitempty"`
	Domain                        *string                                     `json:"domain,omitempty" maxLength:"253"`
	RateMode                      *string                                     `json:"rate_mode,omitempty" enum:"manual,automatic"`
	Currency                      *string                                     `json:"currency,omitempty" pattern:"^[A-Z]{3}$"`
	CurrencyDecimals              *int                                        `json:"currency_decimals,omitempty" minimum:"0" maximum:"4"`
	Rate                          *string                                     `json:"rate,omitempty" pattern:"^[0-9]{1,9}(\\.[0-9]{1,10})?$" doc:"Market currency per one unit of the shop currency"`
	PriceAdjustmentPercent        *float64                                    `json:"price_adjustment_percent,omitempty" minimum:"-50" maximum:"100"`
	Rounding                      *string                                     `json:"rounding,omitempty" enum:"none,whole,x99"`
	Languages                     []string                                    `json:"languages,omitempty" minItems:"1" maxItems:"10" uniqueItems:"true" doc:"Locales such as fr_FR; the first is the market default"`
}

// MarketCountry is a country the platform lists with its states/provinces; a state's
// code is its member code CC:SS (market-inheritance.md "Sub-region markets").
type MarketCountry struct {
	Code   string        `json:"code"`
	Name   string        `json:"name"`
	States []MarketState `json:"states"`
}

type MarketState struct {
	Code string `json:"code" doc:"Member code CC:SS"`
	Name string `json:"name"`
}

type MarketCurrency struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Symbol string `json:"symbol"`
}

type MarketLanguage struct {
	Locale string `json:"locale"`
	Name   string `json:"name"`
}

type MarketOptions struct {
	Countries  []MarketCountry  `json:"countries"`
	Currencies []MarketCurrency `json:"currencies"`
	Languages  []MarketLanguage `json:"languages"`
}

// MarketInertScope is a custom-data market document or discount scoped to a
// shipping-only market, where the scope has no effect.
type MarketInertScope struct {
	MarketID string `json:"market_id" doc:"The shipping-only market"`
	Kind     string `json:"kind" enum:"custom_data,discount"`
	ID       int64  `json:"id" doc:"Discount ID, or the custom data owner ID"`
	Name     string `json:"name" doc:"Discount title, or the custom data owner type"`
}

type FXState struct {
	Status    string `json:"status" enum:"pending,current,failed,stale"`
	Provider  string `json:"provider,omitempty"`
	Date      string `json:"date,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Error     string `json:"error,omitempty"`
}

type GatewayCurrencies struct {
	Decimals    map[string]int `json:"decimals,omitempty" doc:"Required currency precision for each supported provider currency."`
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Status      string         `json:"status" enum:"known,unknown,any"`
	Currencies  []string       `json:"currencies"`
	Conditional []string       `json:"conditional"`
	Message     string         `json:"message"`
}

type MarketSettings struct {
	CommerceOptions  []MarketCommerceGroup `json:"commerce_options,omitempty"`
	AvailableDomains []string              `json:"available_domains"`
	Gateways         []GatewayCurrencies   `json:"gateways"`

	FX map[string]FXState `json:"fx,omitempty"`

	Version      string             `json:"version" doc:"The markets document's version; send it back as expected_version"`
	Pending      bool               `json:"pending" doc:"True while the newest saved markets have not reached the store"`
	ShopCurrency string             `json:"shop_currency"`
	SourceLocale string             `json:"source_locale" doc:"The site language; other market languages can be translated"`
	Markets      []Market           `json:"markets"`
	Conflicts    []string           `json:"conflicts" doc:"Always empty: no plugin converts currencies on the platform"`
	Options      *MarketOptions     `json:"options,omitempty"`
	InertScopes  []MarketInertScope `json:"inert_scopes" doc:"Read-only: custom data and discounts scoped to shipping-only markets"`
}

type SaveInput struct {
	ExpectedVersion string        `json:"expected_version" minLength:"1" maxLength:"64"`
	Markets         []MarketInput `json:"markets" minItems:"1" maxItems:"50"`
}

func mapDTO[A, B any](values []A, convert func(A) B) []B {
	if values == nil {
		return nil
	}
	out := make([]B, len(values))
	for i, v := range values {
		out[i] = convert(v)
	}
	return out
}

func settingsDTO(v module.MarketSettings) MarketSettings {
	out := MarketSettings{AvailableDomains: v.AvailableDomains, Gateways: mapDTO(v.Gateways, func(g module.GatewayCurrencies) GatewayCurrencies { return GatewayCurrencies(g) }), Version: v.Version, Pending: v.Pending, ShopCurrency: v.ShopCurrency, SourceLocale: v.SourceLocale, Markets: mapDTO(v.Markets, marketOutput), Conflicts: v.Conflicts}
	out.InertScopes = []MarketInertScope{}
	for _, s := range v.InertScopes {
		out.InertScopes = append(out.InertScopes, MarketInertScope(s))
	}
	out.CommerceOptions = []MarketCommerceGroup{}
	for _, g := range v.CommerceOptions {
		fields := []core.CommerceField{}
		for _, f := range g.Fields {
			choices := []core.CommerceChoice{}
			for _, c := range f.Choices {
				choices = append(choices, core.CommerceChoice(c))
			}
			fields = append(fields, core.CommerceField{ID: f.ID, Label: f.Label, Help: f.Help, Type: f.Type, Value: f.Value, Readonly: f.Readonly, Choices: choices})
		}
		out.CommerceOptions = append(out.CommerceOptions, MarketCommerceGroup{ID: g.ID, Label: g.Label, Fields: fields})
	}
	if v.FX != nil {
		out.FX = map[string]FXState{}
		for key, state := range v.FX {
			out.FX[key] = FXState(state)
		}
	}
	if v.Options != nil {
		out.Options = &MarketOptions{Countries: mapDTO(v.Options.Countries, func(x module.MarketCountry) MarketCountry {
			return MarketCountry{Code: x.Code, Name: x.Name, States: mapDTO(x.States, func(s module.MarketState) MarketState { return MarketState(s) })}
		}), Currencies: mapDTO(v.Options.Currencies, func(x module.MarketCurrency) MarketCurrency { return MarketCurrency(x) }), Languages: mapDTO(v.Options.Languages, func(x module.MarketLanguage) MarketLanguage { return MarketLanguage(x) })}
	}
	return out
}

// marketInput drops the read-only fields a client may send back.
func marketInput(m MarketInput) module.MarketInput {
	out := module.MarketInput{ConsentMode: m.ConsentMode, LowestPriorPriceSource: m.LowestPriorPriceSource, UnitPriceSource: m.UnitPriceSource, TaxShippingNoticeSource: m.TaxShippingNoticeSource, DeliveryTimeSource: m.DeliveryTimeSource, ConfirmationPolicies: m.ConfirmationPolicies, CheckoutPolicies: m.CheckoutPolicies, CheckoutAcknowledgements: m.CheckoutAcknowledgements, CheckoutButton: m.CheckoutButton, ShippingCostText: m.ShippingCostText, WithdrawalSource: m.WithdrawalSource, WithdrawalEnabled: m.WithdrawalEnabled, ShowUnitPrice: m.ShowUnitPrice, ShowTaxShippingNotice: m.ShowTaxShippingNotice, ShowDeliveryTime: m.ShowDeliveryTime, ShowLowestPriorPrice: m.ShowLowestPriorPrice, ID: m.ID, Name: m.Name, Countries: m.Countries, Active: m.Active, Primary: m.Primary, Inheritance: m.Inheritance, Domain: m.Domain, RateMode: m.RateMode, Currency: m.Currency, CurrencyDecimals: m.CurrencyDecimals, Rate: m.Rate, PriceAdjustmentPercent: m.PriceAdjustmentPercent, Rounding: m.Rounding, Languages: m.Languages}
	if m.Commerce != nil {
		out.Commerce = &module.MarketCommerce{Taxes: toModule(m.Commerce.Taxes), Checkout: toModule(m.Commerce.Checkout)}
	}
	return out
}

func marketOutput(m module.Market) Market {
	out := Market{ConsentMode: m.ConsentMode, EffectiveConsentMode: m.EffectiveConsentMode, LowestPriorPriceSource: disclosureSource(m.ShowLowestPriorPrice), UnitPriceSource: disclosureSource(m.ShowUnitPrice), TaxShippingNoticeSource: disclosureSource(m.ShowTaxShippingNotice), DeliveryTimeSource: disclosureSource(m.ShowDeliveryTime), ConfirmationPolicies: m.ConfirmationPolicies, EffectiveConfirmationPolicies: m.EffectiveConfirmationPolicies, CheckoutPolicies: m.CheckoutPolicies, EffectiveCheckoutPolicies: m.EffectiveCheckoutPolicies, CheckoutAcknowledgements: m.CheckoutAcknowledgements, CheckoutButton: m.CheckoutButton, EffectiveCheckoutButton: m.EffectiveCheckoutButton, ShippingCostText: m.ShippingCostText, WithdrawalSource: m.WithdrawalSource, WithdrawalEnabled: m.WithdrawalEnabled, ShowUnitPrice: m.ShowUnitPrice, ShowTaxShippingNotice: m.ShowTaxShippingNotice, ShowDeliveryTime: m.ShowDeliveryTime, ShowLowestPriorPrice: m.ShowLowestPriorPrice, EffectiveUnitPrice: m.EffectiveUnitPrice, EffectiveTaxShippingNotice: m.EffectiveTaxShippingNotice, EffectiveDeliveryTime: m.EffectiveDeliveryTime, EffectiveLowestPriorPrice: m.EffectiveLowestPriorPrice, Inheritance: m.Inheritance, ParentID: m.ParentID, Domain: m.Domain, RateMode: m.RateMode, ID: m.ID, Name: m.Name, Primary: m.Primary, Countries: m.Countries, Currency: m.Currency, CurrencyDecimals: m.CurrencyDecimals, Rate: m.Rate, PriceAdjustmentPercent: m.PriceAdjustmentPercent, Rounding: m.Rounding, Languages: m.Languages, Active: m.Active, Storefront: m.Storefront, StorefrontID: m.StorefrontID}
	if m.Commerce != nil {
		out.Commerce = &MarketCommerce{Taxes: fromModule(m.Commerce.Taxes), Checkout: fromModule(m.Commerce.Checkout)}
	}
	return out
}

// toModule and fromModule convert one commerce group between the DTO and module shapes.
func toModule(v *MarketCustomization) *module.MarketCustomization {
	if v == nil {
		return nil
	}
	out := module.MarketCustomization(*v)
	return &out
}

func fromModule(v *module.MarketCustomization) *MarketCustomization {
	if v == nil {
		return nil
	}
	out := MarketCustomization(*v)
	return &out
}

type MarketReadinessCheck struct {
	Code            string   `json:"code" enum:"shipping_options,tax_rates,payment_currency,currency_rate,theme_translations,storefront_route"`
	State           string   `json:"state" enum:"ok,warning,blocking,unknown"`
	Countries       []string `json:"countries,omitempty" doc:"Market countries affected by the shipping or tax check"`
	SourceMarketIDs []string `json:"source_market_ids,omitempty" doc:"Shipping sources for the affected destinations"`
	Locales         []string `json:"locales,omitempty"`
	ThemeID         string   `json:"theme_id,omitempty" format:"uuid"`
	Domain          string   `json:"domain,omitempty"`
}

type MarketReadinessRow struct {
	MarketID string                 `json:"market_id"`
	Name     string                 `json:"name"`
	Checks   []MarketReadinessCheck `json:"checks"`
}

type MarketReadinessReport struct {
	InventoryKnown bool                 `json:"inventory_known"`
	Markets        []MarketReadinessRow `json:"markets"`
}

func readinessDTO(report module.Readiness) MarketReadinessReport {
	return MarketReadinessReport{InventoryKnown: report.InventoryKnown, Markets: mapDTO(report.Markets, func(row module.MarketReadiness) MarketReadinessRow {
		return MarketReadinessRow{MarketID: row.MarketID, Name: row.Name, Checks: mapDTO(row.Checks, func(c module.ReadinessCheck) MarketReadinessCheck { return MarketReadinessCheck(c) })}
	})}
}

func disclosureSource(own *bool) string {
	if own == nil {
		return "inherit"
	}
	return "custom"
}
