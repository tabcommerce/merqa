package discountprops

import (
	"slices"
	"testing"
)

func TestSamplesAndGeneratedCases(t *testing.T) {
	for _, c := range append(Samples(), Generate(42, 500)...) {
		want := c.Expected()
		sum := int64(0)
		for i, v := range want {
			if v < 0 || v > c.Lines[i] {
				t.Fatal(c, want)
			}
			sum += v
		}
		if sum != c.Discount() {
			t.Fatal(c, want)
		}
		slices.Reverse(c.Rules)
		if !slices.Equal(c.Expected(), want) {
			t.Fatal("order affected allocation", c)
		}
	}
}
func TestKnownAnswers(t *testing.T) {
	cases := Samples()
	for i, want := range [][]int64{{1, 1, 0}, {1, 2}, {0, 0}, {2, 3}} {
		if got := cases[i].Expected(); !slices.Equal(got, want) {
			t.Fatalf("%d: %v", i, got)
		}
	}
}
