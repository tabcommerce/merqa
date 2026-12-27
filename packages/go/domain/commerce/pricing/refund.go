package pricing

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"slices"
)

var ErrRefundBalance = errors.New("invalid remaining refund balance")

// RefundBalance is one selected original line, after all prior postings.
// Quantity is the number being returned. Zero allocates money only.
type RefundBalance struct {
	ID                  int64
	Shipping            bool
	Remaining, Quantity int64
	Net                 int64
	Taxes               map[int64]int64
}

type RefundShare struct {
	ID            int64
	Shipping      bool
	Quantity, Net int64
	Taxes         map[int64]int64
}

// SplitRefund rounds a quantity's share of remaining gross once, then divides
// the refund over those gross balances and each share over net and tax rates.
// The final unit consumes the exact remaining balance. A caller may keep an
// excess as unallocated money or require a fully itemized receipt.
func SplitRefund(amount int64, balances []RefundBalance) ([]RefundShare, int64, error) {
	lines := slices.Clone(balances)
	slices.SortFunc(lines, func(a, b RefundBalance) int {
		if a.ID != b.ID {
			return cmp.Compare(a.ID, b.ID)
		}
		if a.Shipping == b.Shipping {
			return 0
		}
		if a.Shipping {
			return 1
		}
		return -1
	})
	gross := make([]int64, len(lines))
	for i, l := range lines {
		if l.ID <= 0 || l.Net < 0 || l.Quantity < 0 || l.Quantity > l.Remaining || (l.Shipping && l.Quantity != 0) ||
			(i > 0 && lines[i-1].ID == l.ID && lines[i-1].Shipping == l.Shipping) {
			return nil, 0, ErrRefundBalance
		}
		gross[i] = l.Net
		for rate, tax := range l.Taxes {
			if rate < 0 || tax < 0 || tax > math.MaxInt64-gross[i] {
				return nil, 0, ErrRefundBalance
			}
			gross[i] += tax
		}
		if l.Quantity > 0 {
			n, r := scaled(gross[i], l.Quantity, l.Remaining)
			if r*2 >= uint64(l.Remaining) {
				n++
			}
			gross[i] = n
		}
	}
	cuts, err := AllocateMinor(amount, gross)
	if err != nil {
		return nil, 0, ErrRefundBalance
	}
	left := amount
	out := make([]RefundShare, 0, len(lines))
	for i, l := range lines {
		if cuts[i] == 0 && l.Quantity == 0 {
			continue
		}
		ids := slices.Sorted(maps.Keys(l.Taxes))
		weights := make([]int64, 1, len(ids)+1)
		weights[0] = l.Net
		for _, rate := range ids {
			weights = append(weights, l.Taxes[rate])
		}
		parts, err := AllocateMinor(cuts[i], weights)
		if err != nil {
			return nil, 0, ErrRefundBalance
		}
		share := RefundShare{ID: l.ID, Shipping: l.Shipping, Quantity: l.Quantity, Net: parts[0], Taxes: map[int64]int64{}}
		for j, rate := range ids {
			if parts[j+1] > 0 {
				share.Taxes[rate] = parts[j+1]
			}
		}
		out = append(out, share)
		left -= cuts[i]
	}
	return out, left, nil
}
