package storefront

import (
	"context"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/themeproto"
	"tabcommerce.io/themeproto/settings"
)

// MarketTheme serves reader as market sees it: Store default merged with the
// market overrides of its chain (packages/contracts/theme-market-overrides.md).
// Unlisted markets continue at their storefront parent in the directory. The
// primary market is Store default and reads the theme unchanged.
func MarketTheme(ctx context.Context, reader themeproto.Reader, dir *data.MarketDirectory, market data.Market) themeproto.Reader {
	if dir == nil || market.ID == "" || market.Primary {
		return reader
	}
	parents := make(map[string]string, len(dir.Markets))
	for _, m := range dir.Markets {
		if !m.Primary {
			parents[m.ID] = m.ParentID
		}
	}
	chain := settings.ReadMarketChain(ctx, reader, market.ID, func(handle string) string { return parents[handle] })
	return settings.MarketReader(reader, chain)
}
