package bootstrap

import (
	"tabcommerce.io/api/internal/modules"
	"tabcommerce.io/api/internal/svc"
)

// Merchants customize themes per market (packages/contracts/theme-market-overrides.md).
func init() {
	composition.Configure = append(composition.Configure, enableThemeMarketOverrides)
}

func enableThemeMarketOverrides(_ *svc.ServiceContext, options *modules.Options) {
	options.ThemeMarketOverrides = true
}
