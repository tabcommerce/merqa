package pricing

import (
	"math"
	"testing"
)

func TestNativeRejectsInvalidResolvedInputs(t *testing.T) {
	line := NativeLine{100, 1, nil}
	withRates := func(rates ...NativeRate) NativeCart {
		return NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{100, 1, rates}}}
	}
	validRate := NativeRate{1, 52500, false}
	tooManyLines := make([]NativeLine, 1001)
	for i := range tooManyLines {
		tooManyLines[i] = line
	}
	tooManyRates := make([]NativeRate, 9)
	for i := range tooManyRates {
		tooManyRates[i] = NativeRate{int64(i + 1), 10000, false}
	}
	for _, tc := range []struct {
		name string
		cart NativeCart
	}{
		{"missing market scale", NativeCart{MarketDecimals: nil, Lines: []NativeLine{line}}},
		{"empty cart", NativeCart{MarketDecimals: new(2)}},
		{"too many lines", NativeCart{MarketDecimals: new(2), Lines: tooManyLines}},
		{"negative price", NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{-1, 1, nil}}}},
		{"zero quantity", NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{100, 0, nil}}}},
		{"negative quantity", NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{100, -1, nil}}}},
		{"excess quantity even on free line", NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{0, math.MaxInt64, nil}}}},
		{"line multiplication would wrap", NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{math.MaxInt64, 2, nil}}}},
		{"cart sum exceeds limit", NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{1000000000, 1, nil}, {1, 1, nil}}}},
		{"too many rates", withRates(tooManyRates...)},
		{"zero rate id", withRates(NativeRate{0, 100, false})},
		{"negative rate", withRates(NativeRate{2, -1, false})},
		{"rate above 100 percent", withRates(NativeRate{2, 1000001, false})},
		{"duplicate rate on same line", withRates(validRate, validRate)},
		{"conflicting shared rate", NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{1, 1, []NativeRate{validRate}}, {1, 1, []NativeRate{{1, 52500, true}}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PriceNative(tc.cart)
			if err == nil || got.LineNet != nil || got.RateTax != nil || got.Tax != 0 || got.Total != 0 {
				t.Fatalf("expected rejection without partial amounts; err=%v", err)
			}
		})
	}
}

func TestNativeArithmeticCeiling(t *testing.T) {
	// Even the largest accepted subtotal compounded at the maximum rate
	// eight times must not overflow the six-extra-place intermediate.
	rates := make([]NativeRate, 8)
	for i := range rates {
		rates[i] = NativeRate{int64(i + 1), 1000000, true}
	}
	got, err := PriceNative(NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{1000, 1000000, rates}}})
	if err != nil || got.Total != 256000000000 || got.Tax != 255000000000 || got.RateTax[8] != 128000000000 {
		t.Fatalf("got %+v, err %v", got, err)
	}
}
