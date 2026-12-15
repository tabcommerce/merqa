package stores

import (
	module "tabcommerce.io/api/internal/modules/stores"
	platformhttp "tabcommerce.io/platform/http"
)

// Shop is the transport view of the store's commerce settings. admin_url stays in the shape and is
// always empty: there is no other administration to link out to.
type Shop struct {
	Name           string               `json:"name"`
	Currency       string               `json:"currency"`
	CurrencySymbol string               `json:"currency_symbol"`
	PriceDecimals  int                  `json:"price_decimals"`
	WeightUnit     string               `json:"weight_unit"`
	DimensionUnit  string               `json:"dimension_unit"`
	AdminURL       string               `json:"admin_url"`
	Timezone       string               `json:"timezone" doc:"The store's IANA zone or UTC offset (UTC+8)"`
	Inventory      *ShopInventoryPolicy `json:"inventory,omitempty"`
}
type ShopInventoryPolicy struct {
	ReadOnly bool `json:"read_only"`
}

func shopDTO(s module.Shop) Shop {
	return Shop{Name: s.Name, Currency: s.Currency, CurrencySymbol: s.CurrencySymbol, PriceDecimals: s.PriceDecimals, WeightUnit: s.WeightUnit, DimensionUnit: s.DimensionUnit, Timezone: s.Timezone,
		Inventory: &ShopInventoryPolicy{ReadOnly: s.Inventory.ReadOnly}}
}

type inventorySettingsInput struct {
	Body struct {
		ReadOnly bool `json:"read_only" doc:"Prevent platform inventory updates; false by default. Only the merchant changes this setting."`
	}
}
type inventorySettingsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[ShopInventoryPolicy]
}
