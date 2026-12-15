package pricing

import (
	"errors"
	"math"
	"slices"
	"testing"
)

func TestLargestRemainderConservesTotal(t *testing.T) {
	if got := allocate(7, []int64{4, 5, 6}); !slices.Equal(got, []int64{2, 2, 3}) {
		t.Fatal(got)
	}
}
func TestRemainderTieBreaksByLineIndex(t *testing.T) {
	if got := allocate(2, []int64{1, 1, 1}); !slices.Equal(got, []int64{1, 1, 0}) {
		t.Fatal(got)
	}
}
func TestLineDiscountNeverExceedsBase(t *testing.T) {
	if got := allocate(100, []int64{1, 3, 0}); !slices.Equal(got, []int64{1, 3, 0}) {
		t.Fatal(got)
	}
}

// A discount allocated on one tax basis is restated on the other: the shares follow the weights by the
// largest remainder method and always sum to the amount, also when it exceeds the weights' sum.
func TestApportionMinorConservesTheAmountOnAnyBasis(t *testing.T) {
	for _, c := range []struct {
		amount  int64
		weights []int64
		want    []int64
	}{
		{702, []int64{590}, []int64{702}},            // 5.90 net shown with 19% tax
		{2261, []int64{0, 1900}, []int64{0, 2261}},   // a gift's line belongs to its rule alone
		{100, []int64{1, 1, 1}, []int64{34, 33, 33}}, // ties go to the lower index
		{1191, []int64{500, 300, 200}, []int64{596, 357, 238}},
		{7, []int64{10, 10, 10, 10}, []int64{2, 2, 2, 1}}, // scaling down keeps the same rule
		{0, []int64{5, 5}, []int64{0, 0}},
		{9, []int64{0, 0}, []int64{0, 0}}, // nothing to attribute the amount to
		{math.MaxInt64, []int64{math.MaxInt64 / 2, math.MaxInt64 / 2}, []int64{math.MaxInt64/2 + 1, math.MaxInt64 / 2}},
	} {
		got, err := ApportionMinor(c.amount, c.weights)
		if err != nil || !slices.Equal(got, c.want) {
			t.Fatalf("ApportionMinor(%d, %v) = %v, %v; want %v", c.amount, c.weights, got, err, c.want)
		}
	}
	for _, bad := range []struct {
		amount  int64
		weights []int64
	}{{-1, []int64{1}}, {1, []int64{-1}}, {1, []int64{math.MaxInt64, 1}}} {
		if _, err := ApportionMinor(bad.amount, bad.weights); !errors.Is(err, ErrPromotionFacts) {
			t.Fatalf("ApportionMinor(%d, %v): %v", bad.amount, bad.weights, err)
		}
	}
	// Conservation and bounds over a deterministic sweep: every share is within one unit of its exact quotient.
	seed := uint64(1)
	next := func(n int64) int64 {
		seed = seed*6364136223846793005 + 1442695040888963407
		return int64(seed>>33) % n
	}
	for range 5000 {
		weights := make([]int64, 1+next(6))
		var total int64
		for i := range weights {
			weights[i] = next(100000)
			total += weights[i]
		}
		amount := next(250000)
		got, err := ApportionMinor(amount, weights)
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for i, n := range got {
			sum += n
			if total > 0 {
				floor := amount * weights[i] / total
				if n < floor || n > floor+1 {
					t.Fatalf("share %d of ApportionMinor(%d, %v) = %d, exact floor %d", i, amount, weights, n, floor)
				}
			}
		}
		if total > 0 && sum != amount || total == 0 && sum != 0 {
			t.Fatalf("ApportionMinor(%d, %v) = %v sums to %d", amount, weights, got, sum)
		}
	}
}
