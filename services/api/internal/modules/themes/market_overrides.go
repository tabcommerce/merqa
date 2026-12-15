package themes

import (
	"errors"

	"tabcommerce.io/themeproto/settings"
)

// ErrMarketOverridesUnavailable: a merchant write carries market override
// files (config/markets.json, *.context.<market>.json) in an edition without
// them (packages/contracts/theme-market-overrides.md "Editions").
var ErrMarketOverridesUnavailable = errors.New("theme customizations per market are not available in this edition")

// MarketOverridesEnabled reports whether merchants may write market files.
func (s *Service) MarketOverridesEnabled() bool { return s.deps.MarketOverrides }

// checkMarketFiles refuses market files written without the edition.
// Deleting one is always allowed.
func (s *Service) checkMarketFiles(paths ...string) error {
	if s.deps.MarketOverrides {
		return nil
	}
	for _, p := range paths {
		if settings.IsMarketFile(p) {
			return ErrMarketOverridesUnavailable
		}
	}
	return nil
}
