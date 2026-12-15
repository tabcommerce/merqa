package orders

import (
	"context"
	"encoding/json"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/domain/commerce/pricing"
)

// The caller holds the order lock and has recorded this refund's line amounts.
func recordDiscountRefund(ctx context.Context, q *sqlc.Queries, o *record, full bool) error {
	rows, err := q.RefundDiscountBasis(ctx, o.ID)
	if err != nil {
		return err
	}
	basis := make([]pricing.DiscountRefundBasis, len(rows))
	for i, r := range rows {
		basis[i] = pricing.DiscountRefundBasis(r)
	}
	updates, err := pricing.DiscountRefundUpdates(basis, full)
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}
	batch, err := json.Marshal(updates)
	if err != nil {
		return err
	}
	return q.SetDiscountRefunds(ctx, batch)
}
