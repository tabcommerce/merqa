package catalogstock

import (
	"slices"
	"testing"

	"tabcommerce.io/domain/commerce/pricing"
)

func TestStorefrontCatalogPriceSharesTheCartTaxAndCurrencyBasis(t *testing.T) {
	parent := &pricing.AssignedCatalog{
		ID: "wholesale", Selection: "all",
		Source: pricing.CatalogMarket{Currency: "USD", Rate: "1", Decimals: 2, Rounding: "none"},
		Prices: map[int64]pricing.CatalogItemPrice{
			7: {FixedPrice: "20", CompareAtPrice: "26", Tiers: []pricing.CatalogTier{
				{MinimumQuantity: 2, Price: "18"}, {MinimumQuantity: 5, Price: "15"},
			}},
		},
	}
	m := Market{
		ID: "fr", DisplayCountry: "FR", DisplayShop: true,
		Money: pricing.CatalogMarket{Currency: "EUR", Rate: "0.5", Decimals: 2, Rounding: "none"},
		stack: map[string]pricing.CatalogStackMarket{
			"us": {Direct: parent},
			"fr": {ParentID: "us", InheritCatalogs: true},
		},
	}
	p, listed, err := m.StorefrontPrice(6, 7, "40", "30")
	if err != nil || !listed || p.CatalogID != parent.ID || p.Unit != 1000 || p.CompareAt == nil || *p.CompareAt != 1300 {
		t.Fatalf("fixed and comparison price: %+v %v", p, err)
	}
	want := []QuantityPrice{{MinimumQuantity: 2, Unit: 900}, {MinimumQuantity: 5, Unit: 750}}
	if !slices.Equal(p.Tiers, want) {
		t.Fatalf("converted breaks: %+v", p.Tiers)
	}
	for _, tier := range p.Tiers {
		cart, err := m.Price(6, 7, "40", "30", tier.MinimumQuantity)
		if err != nil || cart.Unit != tier.Unit || cart.CompareAt == nil || *cart.CompareAt != *p.CompareAt {
			t.Fatalf("cart price for %d units: %+v %v", tier.MinimumQuantity, cart, err)
		}
	}
	rules := []pricing.TaxRule{{Rate: pricing.NativeRate{ID: 1, PercentE4: 200000}, Country: "FR", Priority: 1}}
	if err := DisplayPrice(&p, NativeShopRow{}, m, "", rules); err != nil {
		t.Fatal(err)
	}
	want = []QuantityPrice{{MinimumQuantity: 2, Unit: 1080}, {MinimumQuantity: 5, Unit: 900}}
	if p.Unit != 1200 || *p.CompareAt != 1560 || !slices.Equal(p.Tiers, want) {
		t.Fatalf("tax-inclusive display: %+v", p)
	}
}
