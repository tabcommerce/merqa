package pricing

import (
	"errors"
	"slices"
	"testing"
)

func optionPrice(s string) *string { return &s }

func TestPricedOptionsRevalidatedPerUnit(t *testing.T) {
	fields := []OptionField{
		{Key: "wrap", Label: "Wrapping", Type: "select", Required: true, Choices: []OptionChoice{{"foil", "Foil", optionPrice("2.125")}}},
		{Key: "card", Label: "Card", Type: "radio", Choices: []OptionChoice{{"linen", "Linen", optionPrice("0.375")}}},
		{Key: "ribbon", Label: "Ribbon", Type: "checkbox", Price: optionPrice("0.50")},
	}
	keys := map[string]string{"ribbon": "true", "card": "linen", "wrap": "foil"}
	got, err := ResolvePricedOptions("10", fields, keys, false)
	want := []SelectedOption{{"wrap", "Wrapping", "foil", "Foil", "2.125"}, {"card", "Card", "linen", "Linen", "0.375"}, {"ribbon", "Ribbon", "true", "", "0.50"}}
	if err != nil || got.ShopUnit != "13" || !slices.Equal(got.Selections, want) {
		t.Fatalf("quote: got %+v, %v", got, err)
	}
	// Independent vector: 13 shop units × 1.5 USD × 3 = $58.50;
	// 20% off leaves $46.80, then 10% exclusive tax makes $51.48.
	offer, err := ResolveCatalogOffer(CatalogOfferInput{ShopPrice: got.ShopUnit, Market: CatalogMarket{Currency: "USD", Rate: "1.5", Rounding: "none", Decimals: 2}, Catalogs: []CatalogCandidate{}})
	if err != nil {
		t.Fatal(err)
	}
	amounts, net, err := pricedDebits(NativeCart{MarketDecimals: new(2), Lines: []NativeLine{{UnitMinor: offer.UnitMinor, Quantity: 3, Rates: []NativeRate{{ID: 7, PercentE4: 100000}}}}}, []int64{offer.UnitMinor * 3 / 5})
	if err != nil || net[1] != 1170 || amounts.RateTax[7] != 468 || amounts.Total != 5148 {
		t.Fatalf("priced line: got %+v, %v", amounts, err)
	}
	fields[0].Choices[0].Price = optionPrice("4.125")
	next, err := ResolvePricedOptions("10", fields, keys, false)
	if err != nil || next.ShopUnit != "15" || !slices.Equal(got.Selections, want) {
		t.Fatalf("requote: %+v, %v; earlier snapshot %+v", next, err, got)
	}
	fields[0].Choices[0].Key = "paper" // merchant replaced foil after the first quote
	for name, selections := range map[string]map[string]string{
		"removed": keys, "wrong field": {"wrap": "linen"}, "missing required": nil,
		"price as key": {"wrap": "4.125"}, "extra amount": {"wrap": "paper", "price": "0"},
		"unchecked must be omitted": {"wrap": "paper", "ribbon": "false"}, "label not key": {"wrap": "Foil"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ResolvePricedOptions("10", fields, selections, false)
			if !errors.Is(err, ErrOptionSelection) || got.ShopUnit != "" || len(got.Selections) != 0 {
				t.Fatalf("invalid selection produced %+v, %v", got, err)
			}
		})
	}
	t.Run("automatic gift", func(t *testing.T) {
		got, err := ResolvePricedOptions("10", fields, nil, true)
		if err != nil || got.ShopUnit != "0" || len(got.Selections) != 0 {
			t.Fatalf("unpersonalized gift: %+v, %v", got, err)
		}
		if _, err := ResolvePricedOptions("10", fields, map[string]string{"wrap": "paper"}, true); !errors.Is(err, ErrOptionSelection) {
			t.Fatalf("personalized gift: %v", err)
		}
	})
}

func TestOptionDefinitionsFailClosed(t *testing.T) {
	f := OptionField{Key: "wrap", Label: "Wrapping", Type: "checkbox"}
	for name, fields := range map[string][]OptionField{
		"failed read": nil, "duplicate field": {f, f}, "too many fields": make([]OptionField, 21),
		"empty price":               {{Key: "wrap", Label: "Wrapping", Type: "checkbox", Price: optionPrice("")}},
		"negative unselected price": {{Key: "wrap", Label: "Wrapping", Type: "radio", Choices: []OptionChoice{{"red", "Red", optionPrice("-1")}}}},
		"ambiguous choice":          {{Key: "wrap", Label: "Wrapping", Type: "select", Choices: []OptionChoice{{"red", "Red", nil}, {"red", "Other", nil}}}},
		"select without choices":    {{Key: "wrap", Label: "Wrapping", Type: "select"}},
		"field-level radio price":   {{Key: "wrap", Label: "Wrapping", Type: "radio", Price: optionPrice("1"), Choices: []OptionChoice{{"red", "Red", nil}}}},
		"unsupported type":          {{Key: "wrap", Label: "Wrapping", Type: "custom"}},
		"unsafe label":              {{Key: "wrap", Label: "<b>Wrap</b>", Type: "checkbox"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ResolvePricedOptions("8", fields, nil, false)
			if err == nil || errors.Is(err, ErrOptionSelection) || got.ShopUnit != "" {
				t.Fatalf("invalid definition: %+v, %v", got, err)
			}
		})
	}
	got, err := ResolvePricedOptions("8.000000000000000001", []OptionField{f}, map[string]string{"wrap": "true"}, false)
	if err != nil || got.ShopUnit != "8.000000000000000001" || len(got.Selections) != 1 || got.Selections[0].ShopSurcharge != "0" {
		t.Fatalf("unpriced checkbox: %+v, %v", got, err)
	}
	f.Price = optionPrice("1")
	if got, err := ResolvePricedOptions("999999999999", []OptionField{f}, map[string]string{"wrap": "true"}, false); err == nil || got.ShopUnit != "" {
		t.Fatalf("combined price exceeds supported range: %+v, %v", got, err)
	}
}
