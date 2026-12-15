package publicapi

import (
	"context"

	platformhttp "tabcommerce.io/platform/http"
)

// Shop is what a credential may know about its own store (public-admin-api.md "Shop and capabilities").
// Every field is listed here on purpose: nothing about the site's administration, connection, billing
// or owner is part of it.
type Shop struct {
	Name            string   `json:"name"`
	Email           string   `json:"email" doc:"The store's sender email: Woo's From address for store emails, else the WordPress admin email; empty when neither is valid"`
	Currency        string   `json:"currency" doc:"ISO 4217"`
	PriceDecimals   int      `json:"price_decimals" doc:"Decimals the store's prices use; convert to minor units with it"`
	WeightUnit      string   `json:"weight_unit" doc:"kg, g, lbs or oz: the unit product and order line weights are in; empty when the store's Bridge does not report it"`
	Timezone        string   `json:"timezone" doc:"The store's IANA zone or UTC offset, the zone discount dates are interpreted in; empty when the store's Bridge does not report it"`
	Country         string   `json:"country" doc:"The store address country (ISO 3166-1 alpha-2); empty when the store's Bridge does not report it"`
	ShipFromCountry string   `json:"ship_from_country" doc:"Where parcels ship from: the country of the first active location that fulfills online orders (ISO 3166-1 alpha-2); empty without one or from an older Bridge"`
	Capabilities    []string `json:"capabilities" doc:"Operation families this store supports now: products, inventory, collections, and discounts when the store's Bridge supports versioned discount writes. Scopes still decide what a credential may call."`
}
type shopOutput struct {
	Body platformhttp.Envelope[Shop]
}

func (h *Handler) shopFacts(ctx context.Context, _ *struct{}) (*shopOutput, error) {
	facts, e := h.shop(ctx, admission(ctx).StoreID)
	if e != nil {
		return nil, mapError(e)
	}
	capabilities := []string{"products", "inventory", "collections"}
	if facts.DiscountVersions {
		capabilities = append(capabilities, "discounts")
	}
	return &shopOutput{Body: platformhttp.Data(Shop{Name: facts.Name, Email: facts.Email, Currency: facts.Currency, PriceDecimals: facts.PriceDecimals, Timezone: facts.Timezone, WeightUnit: facts.WeightUnit, Country: facts.Country, ShipFromCountry: facts.ShipFromCountry, Capabilities: capabilities})}, nil
}
