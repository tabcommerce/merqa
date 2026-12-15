package pricing

import (
	"cmp"
	"math"
	"math/bits"
	"slices"
)

// scaled returns the floor and remainder without overflowing the 64-bit product.
// Callers bound the quotient by the original cart balance.
func scaled(a, b, den int64) (int64, uint64) {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	q, r := bits.Div64(hi, lo, uint64(den))
	return int64(q), r
}

func allocate(amount int64, bases []int64) []int64 {
	var total int64
	for _, b := range bases {
		total += b
	}
	cuts := make([]int64, len(bases))
	if amount == 0 || total == 0 {
		return cuts
	}
	if amount >= total {
		return slices.Clone(bases)
	}
	remainders := make([]uint64, len(bases))
	var partial []int
	left := amount
	for i, b := range bases {
		cuts[i], remainders[i] = scaled(b, amount, total)
		left -= cuts[i]
		if remainders[i] != 0 {
			partial = append(partial, i)
		}
	}
	awardRemainders(cuts, partial, left, func(i, j int) int { return cmp.Compare(remainders[j], remainders[i]) })
	return cuts
}

func awardRemainders(cuts []int64, partial []int, extra int64, compare func(int, int) int) {
	slices.SortFunc(partial, func(i, j int) int { return cmp.Or(compare(i, j), cmp.Compare(i, j)) })
	for _, i := range partial[:extra] {
		cuts[i]++
	}
}

// AllocateMinor distributes a nonnegative amount across nonnegative minor-unit balances.
func AllocateMinor(amount int64, bases []int64) ([]int64, error) {
	if amount < 0 {
		return nil, ErrPromotionFacts
	}
	var total int64
	for _, base := range bases {
		if base < 0 || base > math.MaxInt64-total {
			return nil, ErrPromotionFacts
		}
		total += base
	}
	return allocate(amount, bases), nil
}

// ApportionMinor restates a nonnegative amount over nonnegative weights by the largest remainder
// method: each share is the floor of its exact quotient, and the units left over go one each to the
// largest fractions, ties to the lower index. The shares sum to the amount whatever the weights sum
// to, so a discount allocated on one tax basis can be shown on the other without losing a unit.
// With every weight zero there is nothing to attribute the amount to and every share is zero.
func ApportionMinor(amount int64, weights []int64) ([]int64, error) {
	if amount < 0 {
		return nil, ErrPromotionFacts
	}
	var total int64
	for _, w := range weights {
		if w < 0 || w > math.MaxInt64-total {
			return nil, ErrPromotionFacts
		}
		total += w
	}
	shares := make([]int64, len(weights))
	if amount == 0 || total == 0 {
		return shares, nil
	}
	remainders := make([]uint64, len(weights))
	var partial []int
	left := amount
	for i, w := range weights {
		// w <= total, so the quotient never exceeds the amount.
		shares[i], remainders[i] = scaled(w, amount, total)
		left -= shares[i]
		if remainders[i] != 0 {
			partial = append(partial, i)
		}
	}
	awardRemainders(shares, partial, left, func(i, j int) int { return cmp.Compare(remainders[j], remainders[i]) })
	return shares, nil
}
