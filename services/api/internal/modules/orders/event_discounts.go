package orders

import (
	"context"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/pricing"
)

// AllocationPage returns stable rule/line tuples in the order currency's minor units.
func (s *Service) AllocationPage(ctx context.Context, id, afterRule, afterLine int64, limit int32) ([]pricing.OrderDiscountAllocation, error) {
	rows, err := sqlc.New(s.deps.DB).OrderAllocationPage(ctx, sqlc.OrderAllocationPageParams{OrderID: id, AfterRule: afterRule, AfterLine: afterLine, PageSize: limit})
	out := make([]pricing.OrderDiscountAllocation, 0, len(rows))
	for _, r := range rows {
		out = append(out, pricing.OrderDiscountAllocation(r))
	}
	return out, err
}
