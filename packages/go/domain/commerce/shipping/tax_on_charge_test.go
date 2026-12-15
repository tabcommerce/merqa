package shipping

import (
	"testing"

	"tabcommerce.io/domain/commerce/pricing"
)

// A typed charge is taxed as a quoted rate is: each rate rounded on its own, a compound rate on the charge
// with the unrounded taxes before it, and nothing on a free charge.
func TestTaxOnCharge(t *testing.T) {
	vat := pricing.NativeRate{ID: 1, PercentE4: 190000}
	for _, c := range []struct {
		name     string
		net      int64
		decimals int
		rates    []pricing.NativeRate
		tax      int64
		byRate   map[int64]int64
	}{
		{"one rate", 490, 2, []pricing.NativeRate{vat}, 93, map[int64]int64{1: 93}},
		{"no rate", 490, 2, nil, 0, map[int64]int64{}},
		{"free", 0, 2, []pricing.NativeRate{vat}, 0, map[int64]int64{}},
		// 10.00: 5% = 0.50, then 10% compound on 10.50 = 1.05.
		{"compound", 1000, 2, []pricing.NativeRate{{ID: 2, PercentE4: 100000, Compound: true}, {ID: 1, PercentE4: 50000}}, 155, map[int64]int64{1: 50, 2: 105}},
		{"no decimals", 500, 0, []pricing.NativeRate{{ID: 1, PercentE4: 100000}}, 50, map[int64]int64{1: 50}},
	} {
		tax, byRate, err := TaxOnCharge(c.net, c.decimals, c.rates)
		if err != nil || tax != c.tax || len(byRate) != len(c.byRate) {
			t.Fatalf("%s: tax %d by rate %v, %v", c.name, tax, byRate, err)
		}
		for id, want := range c.byRate {
			if byRate[id] != want {
				t.Fatalf("%s: rate %d taxed %d, want %d", c.name, id, byRate[id], want)
			}
		}
	}
	if _, _, err := TaxOnCharge(-1, 2, nil); err == nil {
		t.Fatal("a negative charge was taxed")
	}
}
