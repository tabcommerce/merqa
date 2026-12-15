package bootstrap

import (
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/svc"
)

// Discounts can target markets (shipping.md "Market shipping options").
func init() {
	composition.Configure = append(composition.Configure, func(_ *svc.ServiceContext, options *modules.Options) {
		options.MarketDiscounts = true
	})
}
