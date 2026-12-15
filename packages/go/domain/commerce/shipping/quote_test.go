package shipping

import (
	"maps"
	"math"
	"slices"
	"testing"

	"tabcommerce.io/domain/commerce/pricing"
)

func TestSplitShipmentRateWinners(t *testing.T) {
	q := NativeRequest{
		Country: "US", State: "CA",
		Markets: []Market{{ID: "base", Primary: true, Active: true, Countries: []string{"US"}, Shipping: "custom"},
			{ID: "west", Active: true, Countries: []string{"US:CA", "US:OR"}, Shipping: "custom"},
			{ID: "bay", ParentID: "west", Active: true, Countries: []string{"US:CA"}, Shipping: "inherit"}},
		Money:               pricing.CatalogMarket{Currency: "EUR", Rate: "1.25", Decimals: 2, Rounding: "x99"},
		MerchandiseNetMinor: 2400, MerchandiseTaxMinor: 100, DisplayIncludesTax: true,
		TaxRates:  []pricing.NativeRate{{ID: 9, PercentE4: 100000}, {ID: 2, PercentE4: 100000, Compound: true}},
		Items:     map[string]NativeItem{"stickers": {Quantity: 3, UnitWeight: "0.4", Collections: []int64{8}}, "book": {Quantity: 1, UnitWeight: "0.2"}},
		Shipments: []RoutedShipment{{10, []ShipmentItem{{"stickers", 2}, {"book", 1}}}, {20, []ShipmentItem{{"stickers", 1}}}},
	}
	flat := Option{ID: 1, MarketID: "west", Enabled: true, Title: "Standard", Rates: []Rate{
		{ID: "all", Type: "flat", Cost: "8", TransitTime: &Transit{2, 5}, DeliveryDetails: "Door"},
		{ID: "west", Type: "flat", Cost: "5", Locations: []int64{10}, TransitTime: &Transit{2, 5}, DeliveryDetails: "Door"},
		{ID: "stickers", Type: "flat", Cost: "2", Collections: []int64{8}, TransitTime: &Transit{3, 5}, DeliveryDetails: "Mailbox"},
	}}
	weight := Option{ID: 2, MarketID: "west", Enabled: true, Rates: []Rate{{ID: "w", Type: "weight", Bands: []Band{{"0", "1", "1.01"}, {"1", "", "2.01"}}}}}
	amount := Option{ID: 3, MarketID: "west", Enabled: true, Rates: []Rate{{ID: "a", Type: "amount", Bands: []Band{{"20", "22", "4"}}}}}
	q.Options = []Option{flat, weight, amount, {ID: 4, MarketID: "west", Enabled: true, FreeOver: "0", Rates: []Rate{{ID: "uncovered", Type: "flat", Cost: "0", Locations: []int64{10}}}},
		{ID: 5, MarketID: "base", Enabled: true, Rates: flat.Rates}, {ID: 6, MarketID: "west", Rates: flat.Rates}}
	got, err := QuoteNative(q)
	if err != nil || len(got) != 3 {
		t.Fatalf("priced options: %+v, %v", got, err)
	}
	f := got[0]
	if f.OptionID != 1 || f.CostMinor != 625 || f.Currency != "EUR" || f.TaxByRate[9] != 63 || f.TaxByRate[2] != 69 || f.TaxMinor != 132 || f.DeliveryDetails != "Door · Mailbox" || f.TransitTime == nil || *f.TransitTime != (Transit{3, 5}) || len(f.Shipments) != 2 {
		t.Fatalf("flat: %+v", f)
	}
	if f.Shipments[0].RateID != "west" || f.Shipments[0].PriceMinor != 625 || f.Shipments[0].Included || !slices.Equal(f.Shipments[0].Lines, q.Shipments[0].Lines) || f.Shipments[1].RateID != "stickers" || !f.Shipments[1].Included || f.Shipments[1].PriceMinor != 0 {
		t.Fatalf("flat breakdown: %+v", f.Shipments)
	}
	// Weight thresholds stay in store units. Convert the total once (3.02 * 1.25), not the sum of rounded display rows.
	if w := got[1]; w.OptionID != 2 || w.CostMinor != 378 || w.Shipments[0].PriceMinor != 251 || w.Shipments[1].PriceMinor != 126 || w.Shipments[1].Included {
		t.Fatalf("weight: %+v", w)
	}
	if a := got[2]; a.OptionID != 3 || a.CostMinor != 500 || !a.Shipments[1].Included {
		t.Fatalf("amount: %+v", a)
	}
	t.Run("free at the converted gross threshold, not one minor unit below", func(t *testing.T) {
		q := q
		flat := flat
		flat.FreeOver = "20"
		q.Options = []Option{flat}
		for _, tc := range []struct {
			net, cost int64
			free      bool
		}{{2399, 625, false}, {2400, 0, true}} {
			q.MerchandiseNetMinor = tc.net
			got, err := QuoteNative(q)
			if err != nil || len(got) != 1 || got[0].CostMinor != tc.cost || got[0].Shipments[1].Included == tc.free || tc.free && (got[0].TaxMinor != 0 || got[0].Shipments[0].PriceMinor != 0) {
				t.Fatalf("net %d: %+v, %v", tc.net, got, err)
			}
		}
	})
	t.Run("gap in the most specific band never falls back", func(t *testing.T) {
		q := q
		weight := weight
		weight.Rates = append(slices.Clone(weight.Rates), Rate{ID: "specific", Type: "weight", Collections: []int64{8}, Bands: []Band{{"1", "", "20"}}})
		q.Options = []Option{weight}
		got, err := QuoteNative(q)
		if err != nil || len(got) != 0 {
			t.Fatalf("gap: %+v, %v", got, err)
		}
	})
	t.Run("unassigned ignores location-limited rates even at a free threshold", func(t *testing.T) {
		q := q
		q.Shipments = slices.Clone(q.Shipments)
		q.Shipments[1].LocationID = 0
		q.Options = []Option{{ID: 7, MarketID: "west", Enabled: true, FreeOver: "0", Rates: []Rate{{ID: "named", Type: "flat", Cost: "1", Locations: []int64{10, 20}}}}}
		got, err := QuoteNative(q)
		if err != nil || len(got) != 0 {
			t.Fatalf("unassigned: %+v, %v", got, err)
		}
	})
	t.Run("a partial route cannot quote a partial charge", func(t *testing.T) {
		q := q
		q.Shipments = q.Shipments[:1]
		got, err := QuoteNative(q)
		if err == nil || len(got) != 0 {
			t.Fatalf("incomplete: %+v, %v", got, err)
		}
	})
	t.Run("one routed location cannot charge weight twice", func(t *testing.T) {
		q := q
		q.Shipments = slices.Clone(q.Shipments)
		q.Shipments[1].LocationID = q.Shipments[0].LocationID
		got, err := QuoteNative(q)
		if err == nil || len(got) != 0 {
			t.Fatalf("repeated shipment: %+v, %v", got, err)
		}
	})
	t.Run("collection before location, both before either; earlier rate on a tie", func(t *testing.T) {
		q := q
		flat := flat
		q.Items = map[string]NativeItem{"stickers": q.Items["stickers"]}
		q.Shipments = []RoutedShipment{{10, []ShipmentItem{{"stickers", 2}}}, {20, []ShipmentItem{{"stickers", 1}}}}
		flat.Rates = append(slices.Clone(flat.Rates),
			Rate{ID: "both", Type: "flat", Cost: "1", Collections: []int64{8}, Locations: []int64{20}},
			Rate{ID: "same", Type: "flat", Cost: "1", Collections: []int64{8}, Locations: []int64{20}})
		q.Options = []Option{flat}
		got, err := QuoteNative(q)
		if err != nil || len(got) != 1 || got[0].Shipments[0].RateID != "stickers" || got[0].Shipments[1].RateID != "both" || got[0].TransitTime != nil {
			t.Fatalf("specificity: %+v, %v", got, err)
		}
	})
}

func TestShippingSourcesOverlapAndInactiveAncestors(t *testing.T) {
	markets := []Market{
		{ID: "base", Primary: true, Active: true, Countries: []string{"GB"}, Shipping: "custom"},
		{ID: "b", ParentID: "zone", Active: true, Countries: []string{"US:CA", "US:OR"}, Shipping: "inherit"},
		{ID: "zone", Active: false, Countries: []string{"US"}, Shipping: "custom"},
		{ID: "a", Active: true, Countries: []string{"US:CA", "US:WA"}, Shipping: "custom"},
	}
	for _, tc := range []struct {
		state string
		want  []string
	}{{"CA", []string{"a", "base"}}, {"OR", []string{"base"}}, {"", nil}, {"TX", nil}} {
		got, err := shippingSources(markets, "US", tc.state)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("%s: %v, %v", tc.state, got, err)
		}
	}
	markets[3].Shipping = "inherit"
	got, err := shippingSources(markets, "US", "CA")
	if err != nil || !slices.Equal(got, []string{"base"}) {
		t.Fatalf("shared source: %v, %v", got, err)
	}
}

func TestNativeShippingTaxRounding(t *testing.T) {
	for _, tc := range []struct {
		cost, fx       string
		rate, net, tax int64
	}{
		{"0.04", "1.20", 100000, 5, 0}, // 0.048 * 10% = 0.0048 before the charge becomes 0.05
		{"0.06", "1", 83333, 6, 1},     // 0.00499998 becomes 0.005000 in Woo's tax layer
	} {
		q := NativeRequest{Country: "US", Markets: []Market{{ID: "m", Primary: true, Active: true, Countries: []string{"US"}}},
			Money: pricing.CatalogMarket{Currency: "USD", Decimals: 2, Rate: tc.fx}, TaxRates: []pricing.NativeRate{{ID: 1, PercentE4: tc.rate}},
			Items: map[string]NativeItem{"line": {Quantity: 1}}, Shipments: []RoutedShipment{{Lines: []ShipmentItem{{"line", 1}}}},
			Options: []Option{{MarketID: "m", Enabled: true, Rates: []Rate{{ID: "flat", Type: "flat", Cost: tc.cost}}}}}
		for _, subtotal := range []bool{false, true} {
			q.RoundTaxAtSubtotal = subtotal
			got, err := QuoteNative(q)
			if err != nil || len(got) != 1 || got[0].TaxMinor != tc.tax || got[0].TaxByRate[1] != tc.tax || got[0].CostMinor != tc.net {
				t.Errorf("cost %s × %s rate %d subtotal=%t: %+v, %v", tc.cost, tc.fx, tc.rate, subtotal, got, err)
			}
		}
	}
}

func TestSelectedShippingRateCheckoutAmounts(t *testing.T) {
	q := NativeRequest{Country: "US", Markets: []Market{{ID: "m", Primary: true, Active: true, Countries: []string{"US"}}},
		Money: pricing.CatalogMarket{Currency: "USD", Decimals: 2, Rate: "1"},
		Items: map[string]NativeItem{"x": {Quantity: 2}}, Shipments: []RoutedShipment{{1, []ShipmentItem{{"x", 1}}}, {2, []ShipmentItem{{"x", 1}}}},
		Options:  []Option{{ID: 7, MarketID: "m", Enabled: true, Rates: []Rate{{ID: "flat", Type: "flat", Cost: "0.006015"}}}},
		TaxRates: []pricing.NativeRate{{ID: 8, PercentE4: 100000}, {ID: 4, PercentE4: 500000, Compound: true}, {ID: 9}}}
	quote := func() NativeQuote {
		t.Helper()
		rates, err := QuoteNative(q)
		if err != nil || len(rates) != 1 {
			t.Fatalf("selected rate: %v, %v", rates, err)
		}
		return rates[0]
	}
	for _, scale := range []int{0, 2, 3} {
		q.Money.Decimals = scale
		for _, subtotal := range []bool{false, true} {
			q.RoundTaxAtSubtotal = subtotal
			got := quote()
			// One flat charge across both warehouses. 601.5 → 602; the
			// compound uses 601.5, not 602: 3308.25 → 3308, not 3309.
			wantTax := int64(0)
			if subtotal {
				wantTax = 3910
			} else if scale == 3 {
				wantTax = 4000
			}
			c := got.Checkout
			if c.RateCost != 6015 || c.ShippingTotal != 6015 || !maps.Equal(c.RateTaxes, map[int64]int64{8: 602, 4: 3308, 9: 0}) || c.ShippingTax != wantTax || len(got.Shipments) != 2 || !got.Shipments[1].Included {
				t.Fatalf("scale=%d subtotal=%t: %+v", scale, subtotal, got)
			}
		}
	}
	q.Money.Decimals, q.DisplayIncludesTax = 2, true
	q.Options[0].Rates[0].Cost = "0.006"
	q.TaxRates = []pricing.NativeRate{{ID: 3, PercentE4: 1000000}}
	items, err := pricing.PriceNative(pricing.NativeCart{Inclusive: true, RoundAtSubtotal: true, MarketDecimals: &q.Money.Decimals, Lines: []pricing.NativeLine{{Quantity: 1, UnitMinor: 100, Rates: q.TaxRates}}})
	if err != nil {
		t.Fatal(err)
	}
	got := quote() // inclusive $1 merchandise, but shipping remains $0.006 net + $0.006 tax
	if tax, total, err := got.CartTotals(items); err != nil || got.Checkout.RateTaxes[3] != 6000 || tax != 51 || total != 101 {
		t.Fatalf("inclusive cart: %+v tax=%d total=%d err=%v", got, tax, total, err)
	}
	got.WaiveCharge()
	for _, zero := range []NativeQuote{got, {Currency: "USD", Decimals: 2}} { // in-store pickup has no taxable fee
		if tax, total, err := zero.CartTotals(items); err != nil || tax != 50 || total != 100 || zero.Checkout.RateCost != 0 || zero.Checkout.ShippingTotal != 0 || zero.Checkout.ShippingTax != 0 || len(zero.Checkout.RateTaxes) != 0 {
			t.Fatalf("waiver/pickup: %+v tax=%d total=%d err=%v", zero, tax, total, err)
		}
	}
	for _, free := range []bool{false, true} {
		if free {
			q.Options[0].FreeOver = "0"
		} else {
			q.Options[0].Rates[0].Cost = "0"
		}
		z := quote()
		if z.OptionID != 7 || len(z.Checkout.RateTaxes) != 0 || z.Checkout.RateCost != 0 || z.Checkout.ShippingTax != 0 || z.Checkout.ShippingTotal != 0 {
			t.Fatalf("free=%t: %+v", free, z)
		}
		q.Options[0].Rates[0].Cost = "1"
	}
}

func TestShippingCheckoutRepresentableRange(t *testing.T) {
	q := NativeRequest{Country: "US", Markets: []Market{{ID: "m", Primary: true, Active: true, Countries: []string{"US"}}},
		Money: pricing.CatalogMarket{Currency: "USD", Decimals: 2, Rate: "649657"}, Items: map[string]NativeItem{"x": {Quantity: 1}},
		Shipments: []RoutedShipment{{1, []ShipmentItem{{"x", 1}}}}, Options: []Option{{MarketID: "m", Enabled: true, Rates: []Rate{{ID: "flat", Type: "flat", Cost: "14197294.936951"}}}},
		TaxRates: []pricing.NativeRate{{ID: 1, PercentE4: 1000000}}, RoundTaxAtSubtotal: true}
	got, err := QuoteNative(q)
	if err != nil || len(got) != 1 || got[0].Checkout.RateCost != math.MaxInt64 || got[0].Checkout.RateTaxes[1] != math.MaxInt64 || got[0].Checkout.ShippingTax != math.MaxInt64 {
		t.Fatalf("representable upper limit: %+v %v", got, err)
	}
	for _, tc := range []struct {
		cost, fx string
		rates    []pricing.NativeRate
		subtotal bool
	}{
		{"14197294.936952", "649657", nil, true},         // charge overflows even though minor units fit
		{"0.000001", "0.1", nil, true},                   // cost beyond six decimal places
		{"14197294.936951", "649657", q.TaxRates, false}, // tax rounded up to cents would overflow
		{"14197294.936951", "649657", append(slices.Clone(q.TaxRates), pricing.NativeRate{ID: 2, PercentE4: 1}), true}, // only the tax sum overflows
	} {
		q.Options[0].Rates[0].Cost, q.Money.Rate, q.TaxRates, q.RoundTaxAtSubtotal = tc.cost, tc.fx, tc.rates, tc.subtotal
		if rates, err := QuoteNative(q); err == nil || len(rates) != 0 {
			t.Fatalf("unrepresentable checkout %+v: %+v %v", tc, rates, err)
		}
	}
}

func TestCappedDiscountPreservesDeliveryTaxAndParcelTotal(t *testing.T) {
	q := NativeQuote{Decimals: 2, CostMinor: 500, TaxMinor: 100, TaxByRate: map[int64]int64{2: 100}, Checkout: CheckoutAmounts{RateCost: 5000000, RateTaxes: map[int64]int64{2: 1000000}}, Shipments: []ShipmentQuote{{PriceMinor: 200}, {PriceMinor: 300}}}
	if err := q.DiscountCharge(pricing.NativeAmounts{}, 120); err != nil {
		t.Fatal(err)
	}
	if q.CostMinor != 400 || q.TaxMinor != 80 || q.TaxByRate[2] != 80 || q.Checkout.ShippingTotal != 4000000 || q.Checkout.ShippingTax != 800000 || q.Shipments[0].PriceMinor != 160 || q.Shipments[1].PriceMinor != 240 {
		t.Fatalf("capped delivery: %+v", q)
	}
}

func TestThresholdFromUnrestrictedAmountBand(t *testing.T) {
	q := NativeRequest{Markets: []Market{{ID: "base", Active: true, Primary: true, Countries: []string{"DE"}}}, Money: pricing.CatalogMarket{Currency: "EUR", Rate: "1", Decimals: 2}, Options: []Option{{Enabled: true, MarketID: "base", Rates: []Rate{{Type: "amount", Bands: []Band{{"0", "40", "5"}, {"40", "", "0"}}}}}}}
	got, err := q.FreeShippingThreshold("base")
	if err != nil || got == nil || *got != 4000 {
		t.Fatalf("expected 4000, got %v, %v", got, err)
	}
	q.Options = append(q.Options, Option{Enabled: true, MarketID: "base", Rates: []Rate{{Type: "flat", Cost: "0.00"}}})
	got, err = q.FreeShippingThreshold("base")
	if err != nil || got == nil || *got != 0 {
		t.Fatalf("unconditional free shipping must hide progress: %v, %v", got, err)
	}
}
