package pricing

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"tabcommerce.io/domain/commerce/pricing/internal/ruledb"
)

// ReadDiscountRules loads and compiles the entire candidate set in the caller's snapshot.
func ReadDiscountRules(ctx context.Context, tx pgx.Tx, at time.Time, currency string, codes, marketPath []string) ([]DiscountRule, error) {
	if at.IsZero() || !promotionCurrency.MatchString(currency) {
		return nil, ErrPromotionFacts
	}
	rows, err := ruledb.New(tx).PublishedDiscountRules(ctx, ruledb.PublishedDiscountRulesParams{At: pgtype.Timestamptz{Time: at, Valid: true}, Currency: currency, Codes: codes, MarketPath: marketPath})
	if err != nil {
		return nil, err
	}
	if len(rows) > 1000 {
		return nil, ErrPromotionFacts
	}
	rules := make([]DiscountRule, 0, len(rows))
	for _, r := range rows {
		if !r.NeedsEligibility.Valid || r.NeedsEligibility.Bool {
			return nil, ErrPromotionFacts
		}
		d, err := CompileDefinition(r.Definition)
		if err != nil {
			return nil, err
		}
		var source *string
		if r.Expression.Valid {
			source = &r.Expression.String
		}
		rules = append(rules, DiscountRule{Expression: source, ID: r.ID, Revision: r.Revision, Priority: r.Priority, ExclusiveGroup: r.ExclusiveGroup, Combinable: r.Combinable, CapMinor: r.CapMinor, Method: r.Method, Definition: d})
	}
	return rules, nil
}
