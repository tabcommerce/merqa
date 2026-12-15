// Package discountprops provides deterministic inputs and an integer oracle for D1 tests.
// Line order is the stable line key for remainder ties. Amounts are nonnegative minor
// units and the subtotal fits in int64. The cart cap is an absolute discount ceiling.
package discountprops

import (
	"cmp"
	"math/bits"
	"math/rand"
	"slices"
)

type Rule struct {
	Group string // An empty group stacks; otherwise only the largest award applies.
	Award int64
}
type Case struct {
	Lines []int64
	Rules []Rule
	Cap   int64
}

func Samples() []Case {
	return []Case{
		{[]int64{1, 1, 1}, []Rule{{"", 2}}, 2},
		{[]int64{1, 3}, []Rule{{"promo", 1}, {"promo", 3}}, 4},
		{[]int64{0, 0}, []Rule{{"", 3}}, 5},
		{[]int64{4, 6}, []Rule{{"a", 2}, {"a", 4}, {"", 3}}, 5},
	}
}

// Generate returns reproducible bounded carts, including free lines and empty rule sets.
func Generate(seed int64, count int) []Case {
	rng := rand.New(rand.NewSource(seed))
	var cases []Case
	for range count {
		c := Case{Cap: rng.Int63n(50000), Lines: make([]int64, rng.Intn(20)), Rules: make([]Rule, rng.Intn(12))}
		for i := range c.Lines {
			c.Lines[i] = rng.Int63n(10000)
		}
		for i := range c.Rules {
			c.Rules[i] = Rule{[]string{"", "A", "B"}[rng.Intn(3)], rng.Int63n(5000)}
		}
		cases = append(cases, c)
	}
	return cases
}

func (c Case) Discount() int64 {
	var subtotal int64
	for _, v := range c.Lines {
		subtotal += v
	}
	limit := min(subtotal, c.Cap)
	groups := map[string]int64{}
	var total int64
	for _, r := range c.Rules {
		if r.Group == "" {
			total += min(r.Award, limit-total)
		} else {
			groups[r.Group] = max(groups[r.Group], r.Award)
		}
	}
	for _, v := range groups {
		total += min(v, limit-total)
	}
	return total
}

// Expected apportions the award using exact quotients and largest remainders.
func (c Case) Expected() []int64 {
	out := make([]int64, len(c.Lines))
	award := c.Discount()
	if award == 0 {
		return out
	}
	var subtotal uint64
	for _, v := range c.Lines {
		subtotal += uint64(v)
	}
	type remainder struct {
		index int
		value uint64
	}
	ranking := make([]remainder, len(out))
	left := award
	for i, v := range c.Lines {
		hi, lo := bits.Mul64(uint64(v), uint64(award))
		q, r := bits.Div64(hi, lo, subtotal)
		out[i] = int64(q)
		left -= out[i]
		ranking[i] = remainder{i, r}
	}
	slices.SortStableFunc(ranking, func(a, b remainder) int { return cmp.Compare(b.value, a.value) })
	for _, r := range ranking[:left] {
		out[r.index]++
	}
	return out
}
