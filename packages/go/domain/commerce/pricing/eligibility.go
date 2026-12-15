package pricing

import (
	"context"
	"math"

	"tabcommerce.io/domain/commerce/pricing/expr"
)

// DiscountExpressionEligible checks the nullable expression column before rule composition.
func DiscountExpressionEligible(ctx context.Context, expression *string, facts expr.Snapshot) bool {
	return expression == nil || expr.Eligible(ctx, *expression, facts)
}

// expressionFacts builds the CEL view from paid lines before any rule runs.
func (s DiscountSnapshot) expressionFacts() expr.Snapshot {
	facts := expr.Snapshot{Customer: s.Customer, Market: s.Market, Now: s.At}
	cart := &expr.Cart{Currency: s.Currency, Lines: make([]expr.Line, 0, len(s.Lines))}
	for _, l := range s.Lines {
		if l.Quantity <= 0 || l.ProductID <= 0 || l.Variant < 0 || l.BaseMinor < 0 || l.BaseMinor%l.Quantity != 0 || l.BaseMinor > math.MaxInt64-cart.SubtotalMinor {
			return facts
		}
		cart.SubtotalMinor += l.BaseMinor
		cart.Lines = append(cart.Lines, expr.Line{ProductID: l.ProductID, VariantID: l.Variant, Tags: l.ProductTags, Vendor: l.Vendor, Quantity: l.Quantity, UnitPriceMinor: l.BaseMinor / l.Quantity})
	}
	facts.Cart = cart
	return facts
}
