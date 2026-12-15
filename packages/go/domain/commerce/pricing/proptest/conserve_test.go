package proptest

import "testing"

// CASE-D8-PROP-CONSERVE: every split is the largest-remainder split: shares sum to the amount,
// leftover units go to the largest fractional parts, ties to the lower line index.
func TestLargestRemainderConservation(t *testing.T) {
	cfg := FromEnv(t, iterations)
	allocation := func(t *testing.T, alloc Allocator) {
		for i := range cfg.N {
			c := GenAllocation(NewRand(cfg.Seed + int64(i)))
			if err := ConservedAllocation(alloc, c); err != nil {
				t.Fatalf("seed %d: %v", cfg.Seed+int64(i), err)
			}
		}
	}
	t.Run("allocator/reference", func(t *testing.T) { allocation(t, ReferenceAllocator()) })
	t.Run("allocator/rejects", func(t *testing.T) {
		for _, f := range []fault{faultFloorOnly, faultLeftoverFirst} {
			caught := false
			for i := range faultBudget {
				if ConservedAllocation(reference{fault: f}.allocate, GenAllocation(NewRand(DefaultSeed+int64(i)))) != nil {
					caught = true
					break
				}
			}
			if !caught {
				t.Errorf("allocator fault %d slipped through", f)
			}
		}
	})
	t.Run("allocator/engine", func(t *testing.T) { allocation(t, allocatorUnderTest(t)) })
	t.Run("quote", func(t *testing.T) { gate(t, GenInput, Conserved, faultFloorOnly, faultLeftoverFirst) })
}

// Fixed examples of the tie-break, so a reader sees the rule without running the generator.
func TestLargestRemainderExamples(t *testing.T) {
	for _, c := range []struct {
		total int64
		bases []int64
		want  []int64
	}{
		{1, []int64{1, 1, 1}, []int64{1, 0, 0}},
		{2, []int64{1, 1, 1}, []int64{1, 1, 0}},
		{2, []int64{1, 2}, []int64{1, 1}},
		{10, []int64{3, 3, 4}, []int64{3, 3, 4}},
		{7, []int64{0, 5, 0, 5}, []int64{0, 4, 0, 3}},
		{0, []int64{4, 0}, []int64{0, 0}},
	} {
		got, err := LargestRemainder(c.total, c.bases)
		if err != nil || !equal(got, c.want) {
			t.Errorf("LargestRemainder(%d, %v) = %v, %v; want %v", c.total, c.bases, got, err, c.want)
		}
	}
	if _, err := LargestRemainder(3, []int64{1, 1}); err == nil {
		t.Error("a total above the bases must be rejected")
	}
}

func equal(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
