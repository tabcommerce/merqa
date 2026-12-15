package pricing

import (
	"maps"
	"slices"
	"testing"
)

func pricedDebits(c NativeCart, cuts ...[]int64) (NativeAmounts, map[int64]int64, error) {
	q := PromotionQuote{}
	for i, cut := range cuts {
		q.Applied = append(q.Applied, PromotionOffer{PromotionCandidate: PromotionCandidate{ID: int64(i + 1)}, LineMinor: cut})
	}
	return PriceNativeAfterPromotions(c, q)
}

func TestLineOrderAmountsPreserveInclusiveTaxBeforeCartRounding(t *testing.T) {
	// 3 minor units at 20% inclusive contain exactly half a minor unit of tax.
	// Reducing to 2 leaves 1/3 minor tax; the coupon getter independently rounds to zero.
	a, net, err := pricedDebits(NativeCart{MarketDecimals: new(2), Inclusive: true, Lines: []NativeLine{{3, 1, []NativeRate{{22, 200000, false}}}}}, []int64{1})
	if err != nil || len(a.Lines) != 1 || net[1] != 1 || a.Total != 2 {
		t.Fatalf("inclusive order facts: %+v %v", a, err)
	}
	l := a.Lines[0]
	if l.Subtotal != 2500000 || l.Total != 1666667 || !slices.Equal(l.Rates, []LineRateAmounts{{22, 500000, 333333}}) {
		t.Fatalf("rounded line order facts: %+v", l)
	}
}

func TestWholeOrderDiscountPreservesSeparateDebits(t *testing.T) {
	c := NativeCart{MarketDecimals: new(2), Inclusive: true, Lines: []NativeLine{{3, 1, []NativeRate{{22, 200000, false}}}}}
	a, net, err := pricedDebits(c, []int64{1}, []int64{1})
	// Each cut carries 0.166667 minor units of tax. Together they differ
	// both from rounded coupon getters and from taxing a single cut of two.
	if err != nil || a.DiscountNetMicros != 1666666 || a.DiscountTaxMicros != 333334 || net[1]+net[2] != 2 {
		t.Fatalf("multi-coupon order: %+v %v", a, err)
	}
	q := PromotionQuote{Applied: []PromotionOffer{{PromotionCandidate: PromotionCandidate{ID: 7}, LineMinor: []int64{2}}}}
	a, _, err = PriceNativeAfterPromotions(c, q)
	if err != nil || a.DiscountNetMicros != 1666667 || a.DiscountTaxMicros != 333333 {
		t.Fatalf("platform order: %+v %v", a, err)
	}
}

func TestNative710And100710TaxBasis(t *testing.T) {
	// Full input from the frozen pair. Only the second rate's compound flag
	// changes. IDs and coupon codes are deliberately not fixture identities.
	for _, tc := range []struct {
		compound           bool
		second, tax, total int64
	}{{false, 477, 1430, 22344}, {true, 500, 1453, 22367}} {
		rates := []NativeRate{{ID: 7009, PercentE4: 50000}, {ID: 3, PercentE4: 25000, Compound: tc.compound}}
		got, net, err := pricedDebits(NativeCart{MarketDecimals: new(2), RoundAtSubtotal: true, Lines: []NativeLine{
			{6172, 3, rates}, {2765, 3, nil}, {92, 3, []NativeRate{{ID: 15, PercentE4: 72500}}}, {5121, 4, rates},
		}}, []int64{5823, 5823, 276, 7764}, []int64{3173, 618, 0, 3180})
		if err != nil || !maps.Equal(got.RateTax, map[int64]int64{7009: 953, 3: tc.second, 15: 0}) ||
			!maps.Equal(net, map[int64]int64{1: 19686, 2: 6971}) ||
			!slices.Equal(got.LineNet, []int64{9520, 1854, 0, 9540}) || got.Tax != tc.tax || got.Total != tc.total {
			t.Errorf("compound=%t: got %+v, err %v", tc.compound, got, err)
		}
	}
}

func TestNativeRoundingBoundaries(t *testing.T) {
	pair := []NativeRate{{12, 50000, false}, {13, 25000, false}}
	chain := []NativeRate{{91, 100000, true}, {32, 80000, false}, {6, 200000, true}}
	for _, tc := range []struct {
		name                string
		inclusive, subtotal bool
		lines               []NativeLine
		net                 []int64
		rates               map[int64]int64
		tax, total          int64
	}{
		{"exclusive line", false, false, []NativeLine{{20, 1, pair}, {20, 1, pair}}, []int64{20, 20}, map[int64]int64{12: 2, 13: 2}, 4, 44},
		{"exclusive subtotal", false, true, []NativeLine{{20, 1, pair}, {20, 1, pair}}, []int64{20, 20}, map[int64]int64{12: 2, 13: 1}, 3, 43},
		{"independent rate and total 13351", false, true, []NativeLine{{1275, 2, pair}}, []int64{2550}, map[int64]int64{12: 128, 13: 64}, 191, 2741},
		// Gross three cents includes half a cent of tax: tax half-down, line
		// net half-up. The subtotal rate bucket independently reads half-up.
		{"inclusive line", true, false, []NativeLine{{3, 1, []NativeRate{{22, 200000, false}}}}, []int64{3}, map[int64]int64{22: 0}, 0, 3},
		{"inclusive subtotal", true, true, []NativeLine{{3, 1, []NativeRate{{22, 200000, false}}}}, []int64{3}, map[int64]int64{22: 1}, 0, 3},
		// Regular taxes precede all compound rates; compound order is caller
		// order, not numeric ID. Gross = 10000 * 1.08 * 1.10 * 1.20.
		{"ordered forward", false, true, []NativeLine{{10000, 1, chain}}, []int64{10000}, map[int64]int64{32: 800, 91: 1080, 6: 2376}, 4256, 14256},
		{"ordered reverse", true, true, []NativeLine{{14256, 1, chain}}, []int64{10000}, map[int64]int64{32: 800, 91: 1080, 6: 2376}, 4256, 14256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PriceNative(NativeCart{MarketDecimals: new(2), Lines: tc.lines, Inclusive: tc.inclusive, RoundAtSubtotal: tc.subtotal})
			if err != nil || !slices.Equal(got.LineNet, tc.net) || !maps.Equal(got.RateTax, tc.rates) || got.Tax != tc.tax || got.Total != tc.total {
				t.Fatalf("got %+v, err %v", got, err)
			}
		})
	}
}

func TestNativeMajorUnitRounding(t *testing.T) {
	for _, tc := range []struct {
		scale               int
		coupon, closer, tax int64
	}{{0, 1, 1, 0}, {2, 1, 0, 0}, {3, 0, 0, 1}} {
		// Discounting one gross minor unit at 99.9% tax gives a net
		// 0.500250... minor units. Only at scale 3 does normalizing the
		// major-unit value to six places first produce an exact half.
		c := NativeCart{MarketDecimals: &tc.scale, Inclusive: true, Lines: []NativeLine{{1, 1, []NativeRate{{1, 999000, false}}}}}
		a, net, err := pricedDebits(c, []int64{1})
		if err != nil || net[1] != tc.coupon || a.Total != 0 {
			t.Errorf("scale %d discount: %+v %v", tc.scale, a, err)
		}
		// At 99.99%, the net is 0.500025... minor units. Rounding it
		// as cents would incorrectly erase the one-yen coupon.
		c.Lines[0].Rates[0].PercentE4 = 999900
		a, net, err = pricedDebits(c, []int64{1})
		if net, ok := net[1]; err != nil || !ok || net != tc.closer || a.Total != 0 {
			t.Errorf("scale %d near tie: %+v %v", tc.scale, a, err)
		}
		// A subtotal tax of 0.4996 minor units is normalized in major
		// units for set_total_tax, not for the independent payable/rate.
		c.Inclusive = false
		c.RoundAtSubtotal = true
		c.Lines[0].Rates[0].PercentE4 = 499600
		a, err = PriceNative(c)
		if err != nil || a.Tax != tc.tax || a.RateTax[1] != 0 || a.Total != 1 {
			t.Errorf("scale %d tax: %+v %v", tc.scale, a, err)
		}
	}
}

func TestNativeSubtotalMerchandiseNet(t *testing.T) {
	// 1 / 2.0001 = 0.499975 minor units: WC_Cart stores its aggregate
	// in major units to six places, but the individual line stays unformatted.
	// The last two KWD cases straddle the binary64 sprintf boundary:
	// Woo stores 0.000500 and 0.000499 respectively.
	for _, tc := range []struct {
		scale       int
		rateE4, net int64
	}{{0, 100, 0}, {2, 100, 1}, {3, 100, 1}, {3, 2003, 1}, {3, 2005, 0}} {
		a, err := PriceNative(NativeCart{MarketDecimals: &tc.scale, Inclusive: true, RoundAtSubtotal: true,
			Lines: []NativeLine{{1, 1, []NativeRate{{5, 1000000, false}, {7, tc.rateE4, false}}}}})
		if err != nil || a.MerchandiseNet != tc.net || a.LineNet[0] != 0 || a.Total != 1 {
			t.Errorf("scale %d secondary rate %d subtotal merchandise: %+v %v", tc.scale, tc.rateE4, a, err)
		}
	}
}
