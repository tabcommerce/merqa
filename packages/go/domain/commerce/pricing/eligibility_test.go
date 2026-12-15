package pricing

import (
	"context"
	"testing"

	"tabcommerce.io/domain/commerce/pricing/expr"
)

func TestNullableDiscountExpression(t *testing.T) {
	for _, tc := range []struct {
		source *string
		want   bool
	}{{nil, true}, {new("true"), true}, {new(""), false}, {new("1 / 0 == 1"), false}} {
		if got := DiscountExpressionEligible(context.Background(), tc.source, expr.Snapshot{}); got != tc.want {
			t.Fatalf("eligible=%v, want %v", got, tc.want)
		}
	}
}
