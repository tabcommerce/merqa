package marketpricing

import (
	"context"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/markets"
)

// Plan limits on markets (billing.md "Market and language limits"): the
// metric keys the cloud billing gate checks.
const (
	limitMarkets   = "markets"
	limitLanguages = "languages"
)

// LimitCheck answers nil when the store may hold want of a metric, else an
// HTTP error (402 limit_reached); nil allows everything (OSS, billing off).
type LimitCheck = markets.LimitCheck

// counts are the additional markets (active non-primary storefront markets)
// and the distinct locales of active storefront markets other than the site
// language. Shipping-only markets count for neither (market-inheritance.md
// "Storefront markets and destinations"). markets.IsStorefront derives the
// storefront flag, so a proposed save counts the same way the Storefront will read it.
func counts(list []Market, sourceLocale string) (int64, int64) {
	var extra int64
	locales := map[string]bool{}
	for _, m := range list {
		if !markets.IsStorefront(m) {
			continue
		}
		if !m.Primary {
			extra++
		}
		for _, l := range m.Languages {
			if l != sourceLocale {
				locales[l] = true
			}
		}
	}
	return extra, int64(len(locales))
}

// checkLimits refuses a save that raises a count above the store's plan. A
// save that keeps or lowers a count is never refused, so a store above its
// limit (after a downgrade) keeps editing what it has.
func checkLimits(ctx context.Context, check LimitCheck, store uuid.UUID, sourceLocale string, before, after []Market) error {
	if check == nil {
		return nil
	}
	oldMarkets, oldLanguages := counts(before, sourceLocale)
	newMarkets, newLanguages := counts(after, sourceLocale)
	if newMarkets > oldMarkets {
		if err := check(ctx, store, limitMarkets, newMarkets); err != nil {
			return err
		}
	}
	if newLanguages > oldLanguages {
		if err := check(ctx, store, limitLanguages, newLanguages); err != nil {
			return err
		}
	}
	return nil
}
