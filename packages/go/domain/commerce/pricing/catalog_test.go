package pricing

import "testing"

func TestInheritedCatalogOffer(t *testing.T) {
	market := CatalogMarket{Currency: "EUR", Decimals: 2, Rate: "1", Rounding: "none"}
	child := CatalogCandidate{ID: "child", Included: true, Source: market, FixedPrice: "8.50"}
	parent := CatalogCandidate{ID: "parent", Included: true, Source: market, FixedPrice: "7.20"}
	for _, tc := range []struct {
		name     string
		catalogs []CatalogCandidate
		want     CatalogOffer
	}{
		{"no custom catalog", []CatalogCandidate{}, CatalogOffer{Visible: true, UnitMinor: 999}},
		{"nearest not cheapest", []CatalogCandidate{child, parent}, CatalogOffer{Visible: true, CatalogID: "child", UnitMinor: 850}},
		{"excluded locally but included in parent", []CatalogCandidate{{ID: "child"}, parent}, CatalogOffer{Visible: true, CatalogID: "parent", UnitMinor: 720}},
		{"nowhere in union", []CatalogCandidate{{ID: "child"}, {ID: "parent"}}, CatalogOffer{}},
		{"nearest with no fixed price does not borrow from parent", []CatalogCandidate{{ID: "child", Included: true, Source: market, AdjustmentPercent: "-10"}, parent}, CatalogOffer{Visible: true, CatalogID: "child", UnitMinor: 899}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveCatalogOffer(CatalogOfferInput{Market: market, ShopPrice: "9.99", Catalogs: tc.catalogs})
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
	source := CatalogMarket{Currency: "CAD", Rate: "3", Decimals: 3}
	for _, tc := range []struct {
		name, price, currency, rate, rounding string
		decimals                              int
		want                                  int64
	}{
		// 1.004 / 3 * 2 = 0.669333...; rounding in shop currency first would give 0.66.
		{"cross currency exact until destination", "1.004", "EUR", "2", "none", 2, 67},
		{"decimal leading zeros", "009", "EUR", "2", "none", 2, 600},
		{"destination half up", "1.005", "EUR", "3", "none", 2, 101},
		{"same code retains nominal not x99", "1.005", "CAD", "12", "x99", 2, 101},
		{"whole rounds up", "1.001", "JPY", "3", "whole", 0, 2},
		{"x99 exact ending", "1.990", "EUR", "3", "x99", 3, 1990},
		{"x99 just past ending", "1.991", "EUR", "3", "x99", 3, 2990},
		{"x99 zero stays free", "0", "EUR", "3", "x99", 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := CatalogMarket{Currency: tc.currency, Rate: tc.rate, Decimals: tc.decimals, Rounding: tc.rounding}
			got, err := ResolveCatalogOffer(CatalogOfferInput{Market: m, Catalogs: []CatalogCandidate{{ID: "inherited", Included: true, Source: source, FixedPrice: tc.price}}})
			if err != nil || !got.Visible || got.UnitMinor != tc.want {
				t.Fatalf("got %+v, %v; want %d", got, err, tc.want)
			}
		})
	}
	t.Run("paid quantities by concrete variant", func(t *testing.T) {
		// Two customizations of variant 41, a gift of 41, and sibling 42.
		quantities, err := CatalogPaidQuantities([]CatalogQuantity{{ConcreteID: 41, Quantity: 2}, {ConcreteID: 41, Quantity: 3}, {ConcreteID: 41, Quantity: 1, Gift: true}, {ConcreteID: 42, Quantity: 4}})
		if err != nil || quantities[41] != 5 || quantities[42] != 4 {
			t.Fatalf("paid quantities %v, %v", quantities, err)
		}
		c := CatalogCandidate{ID: "parent", Included: true, Source: source, Tiers: []CatalogTier{{2, "6.000"}, {5, "1.004"}, {6, "0.00"}}}
		m := CatalogMarket{Currency: "EUR", Rate: "2", Decimals: 2, Rounding: "none"}
		for _, tc := range []struct {
			qty  int64
			gift bool
			want int64
		}{
			{1, false, 200}, {quantities[42], false, 200}, // first tier converts to 4.00; may not raise 2.00
			{quantities[41], false, 67}, {quantities[41], true, 0}, {6, false, 0},
		} {
			got, err := ResolveCatalogOffer(CatalogOfferInput{Market: m, ShopPrice: "1", Catalogs: []CatalogCandidate{c}, PaidQuantity: tc.qty, Gift: tc.gift})
			if err != nil || !got.Visible || got.UnitMinor != tc.want {
				t.Fatalf("%+v: got %+v, %v", tc, got, err)
			}
		}
	})
}

func TestCatalogSurchargesSurviveFixedAndTierPriceSelection(t *testing.T) {
	m := CatalogMarket{Currency: "EUR", Rate: "1.5", Decimals: 2, Rounding: "none"}
	c := CatalogCandidate{ID: "origin", Included: true, Source: CatalogMarket{Currency: "CAD", Rate: "3", Decimals: 3}, FixedPrice: "4.002", Tiers: []CatalogTier{{2, "2.004"}}}
	// The fixed/tier component is 2.001/1.002 EUR. The shop-currency
	// surcharge is 0.0045 EUR: neither component rounds up on its own.
	for _, tc := range []struct{ qty, want int64 }{{1, 201}, {2, 101}} {
		in := CatalogOfferInput{Market: m, ShopPrice: "8", Catalogs: []CatalogCandidate{c}, PaidQuantity: tc.qty, Selections: []SelectedOption{{ShopSurcharge: "0.003"}}}
		offer, err := ResolveCatalogOffer(in)
		if err != nil || offer.UnitMinor != tc.want {
			t.Fatalf("quantity %d: got %+v, %v; want %d", tc.qty, offer, err, tc.want)
		}
	}
}

func TestCatalogInvalidInputsDoNotYieldAnOffer(t *testing.T) {
	for name, change := range map[string]func(*CatalogOfferInput){
		"unresolved stack":    func(in *CatalogOfferInput) { in.Catalogs = nil },
		"missing source rate": func(in *CatalogOfferInput) { in.Catalogs[0].Source.Rate = "" },
		"unrepresentable result": func(in *CatalogOfferInput) {
			in.Market.Rate = "999999999"
			in.Catalogs[0].FixedPrice = "999999999999.99"
		},
		"source precision":        func(in *CatalogOfferInput) { in.Catalogs[0].FixedPrice = "0.001" },
		"malformed rate":          func(in *CatalogOfferInput) { in.Market.Rate = "1/2" },
		"nonincreasing threshold": func(in *CatalogOfferInput) { in.Catalogs[0].Tiers = []CatalogTier{{5, "3"}, {5, "2"}} },
		"increasing tier price":   func(in *CatalogOfferInput) { in.Catalogs[0].Tiers = []CatalogTier{{5, "1"}, {6, "2"}} },
	} {
		t.Run(name, func(t *testing.T) {
			m := CatalogMarket{Currency: "EUR", Rate: "2", Decimals: 2, Rounding: "none"}
			c := CatalogCandidate{ID: "parent", Included: true, Source: CatalogMarket{Currency: "CAD", Rate: "1", Decimals: 2}, FixedPrice: "1"}
			in := CatalogOfferInput{Market: m, Catalogs: []CatalogCandidate{c}, ShopPrice: "1"}
			change(&in)
			if got, err := ResolveCatalogOffer(in); err == nil || got.Visible {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestLocationCatalogBasePriceChoosesOnePolicy(t *testing.T) {
	m := CatalogMarket{Currency: "USD", Rate: "1", Decimals: 2, Rounding: "none"}
	older := CatalogCandidate{ID: "older", Location: true, Included: true, Source: m, FixedPrice: "8", CompareAtPrice: "15", Tiers: []CatalogTier{{3, "2"}}}
	newer := CatalogCandidate{ID: "newer", Location: true, Included: true, Source: m, AdjustmentPercent: "-25", Tiers: []CatalogTier{{3, "6"}}}
	regional := CatalogCandidate{ID: "market", Included: true, Source: m, FixedPrice: "1"}
	in := CatalogOfferInput{Market: m, ShopPrice: "10", PaidQuantity: 3, Catalogs: []CatalogCandidate{older, newer, regional}}
	check := func(id string, unit, compare int64) {
		t.Helper()
		got, err := ResolveCatalogOffer(in)
		if err != nil || got != (CatalogOffer{Visible: true, CatalogID: id, UnitMinor: unit}) {
			t.Fatalf("got %+v, %v; want %s at %d", got, err, id, unit)
		}
		was, err := in.CompareAt(got, "14")
		if err != nil || was == nil || *was != compare {
			t.Fatalf("comparison for %s: got %v, %v; want %d", id, was, err, compare)
		}
	}
	check("newer", 600, 1050) // regular price must use the winning adjustment too
	in.Catalogs[0].FixedPrice = "7.50"
	check("older", 200, 1500)
	in.Catalogs[0].Included = false
	in.Catalogs[1].Included = false
	in.Catalogs[2].CompareAtPrice = "3"
	check("market", 100, 300)
}
