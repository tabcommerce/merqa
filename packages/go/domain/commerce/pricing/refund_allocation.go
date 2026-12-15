package pricing

import (
	"math"
	"math/big"
)

// RefundDiscounts returns cumulative attributed discounts in rule ID order.
// Only unreturned units of discount compete for this refund's remainder.
func RefundDiscounts(paid, refunded int64, amounts, previous []int64) ([]int64, error) {
	if paid < 0 || refunded < 0 || refunded > paid || len(amounts) != len(previous) {
		return nil, ErrPromotionFacts
	}
	left := make([]int64, len(amounts))
	var total, already int64
	for i, n := range amounts {
		if n < 0 || n > math.MaxInt64-total || previous[i] < 0 || previous[i] > n {
			return nil, ErrPromotionFacts
		}
		total += n
		already += previous[i]
		left[i] = n - previous[i]
	}
	target := int64(0)
	if paid > 0 {
		product := new(big.Int).Mul(big.NewInt(total), big.NewInt(refunded))
		target = product.Quo(product, big.NewInt(paid)).Int64()
	}
	if target < already {
		return nil, ErrPromotionFacts
	}
	cuts := allocate(target-already, left)
	for i := range cuts {
		cuts[i] += previous[i]
	}
	return cuts, nil
}

// DiscountRefundBasis is a persisted debit plus the line's cumulative paid and returned money.
type DiscountRefundBasis struct {
	LineID, DiscountID, AmountMinor, RefundedMinor, PaidMinor, RefundedMinorPaid int64
}

type DiscountRefundUpdate struct {
	LineID        int64 `json:"line_id"`
	RuleID        int64 `json:"rule_id"`
	RefundedMinor int64 `json:"refunded_minor"`
}

// DiscountRefundUpdates consumes rows ordered by line and rule, under the order lock.
func DiscountRefundUpdates(rows []DiscountRefundBasis, full bool) ([]DiscountRefundUpdate, error) {
	var updates []DiscountRefundUpdate
	for len(rows) > 0 {
		line := rows[0]
		var amounts, previous []int64
		for _, r := range rows {
			if r.LineID != line.LineID {
				break
			}
			amounts = append(amounts, r.AmountMinor)
			previous = append(previous, r.RefundedMinor)
		}
		targets := amounts
		if !full {
			var err error
			targets, err = RefundDiscounts(line.PaidMinor, line.RefundedMinorPaid, amounts, previous)
			if err != nil {
				return nil, err
			}
		}
		for i, n := range targets {
			if n != previous[i] {
				updates = append(updates, DiscountRefundUpdate{line.LineID, rows[i].DiscountID, n})
			}
		}
		rows = rows[len(amounts):]
	}
	return updates, nil
}
