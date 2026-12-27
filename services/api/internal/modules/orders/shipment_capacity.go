package orders

import (
	"maps"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

// An unshipped credit removes a planned unit. Shipped credits and receipts
// already have a shipment and must not reduce shippable capacity twice.
func plannedCapacity(p sqlc.AdminOrderPlanRow) int {
	return int(p.Quantity - p.RefundUnshipped)
}

// shipmentCapacity returns one open quantity per plan row. The line's pending
// quantity already excludes cancellations. Preserve physical slots across all
// warehouses before giving any of the remaining allowance to backorders.
// This mirrors refund_unit_split and reserve_refund_stock without reordering
// the plan presented to the merchant.
func shipmentCapacity(plan []sqlc.AdminOrderPlanRow, fulfillments []sqlc.AdminOrderFulfillmentsRow, pending map[int64]int) []int {
	type source struct{ location, line int64 }
	shipped := map[source]int{}
	unlocated := map[int64]int{}
	for _, f := range fulfillments {
		for _, item := range shippedItems(f.Items) {
			if f.LocationID.Valid {
				shipped[source{f.LocationID.Int64, item.LineID}] += item.Quantity
			} else {
				unlocated[item.LineID] += item.Quantity
			}
		}
	}
	remaining := maps.Clone(pending)
	open := make([]int, len(plan))
	for _, backorder := range []bool{false, true} {
		for i, p := range plan {
			if p.Backorder != backorder {
				continue
			}
			key := source{p.LocationID, p.LineID}
			capacity := plannedCapacity(p)
			here := min(capacity, shipped[key])
			shipped[key] -= here
			loose := min(capacity-here, unlocated[p.LineID])
			unlocated[p.LineID] -= loose
			open[i] = min(capacity-here-loose, remaining[p.LineID])
			remaining[p.LineID] -= open[i]
		}
	}
	return open
}
