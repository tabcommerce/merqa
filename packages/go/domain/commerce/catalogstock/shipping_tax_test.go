package catalogstock

import (
	"testing"

	"tabcommerce.io/domain/commerce/pricing"
)

// Shipping is taxed in the class the store names, or in its items' class: the standard class when any
// taxable item has it or none is taxable, else the first item's.
func TestShippingTaxRates(t *testing.T) {
	rules := []pricing.TaxRule{
		{Rate: pricing.NativeRate{ID: 1, PercentE4: 190000}, Class: "", Country: "DE", Priority: 1, Shipping: true},
		{Rate: pricing.NativeRate{ID: 2, PercentE4: 70000}, Class: "reduced-rate", Country: "DE", Priority: 1, Shipping: true},
		{Rate: pricing.NativeRate{ID: 3, PercentE4: 0}, Class: "zero-rate", Country: "DE", Priority: 1, Shipping: false},
	}
	germany := pricing.TaxAddress{Country: "DE"}
	for _, c := range []struct {
		name, setting string
		items         []string
		address       pricing.TaxAddress
		want          int64 // the rate's id; 0 for none
	}{
		{"inherits the only class", "inherit", []string{"reduced-rate"}, germany, 2},
		{"standard wins among mixed items", "inherit", []string{"reduced-rate", ""}, germany, 1},
		{"the first class among non-standard items", "inherit", []string{"reduced-rate", "zero-rate"}, germany, 2},
		{"standard without taxable items", "inherit", nil, germany, 1},
		{"the class the store names", "reduced-rate", []string{""}, germany, 2},
		{"standard named", "standard", []string{"reduced-rate"}, germany, 1},
		{"a rate that leaves shipping alone", "zero-rate", nil, germany, 0},
		{"an address no rate covers", "inherit", nil, pricing.TaxAddress{Country: "NO"}, 0},
	} {
		got, err := ShippingTaxRates(c.setting, c.items, c.address, rules)
		if err != nil || (c.want == 0) != (len(got) == 0) || c.want != 0 && got[0].ID != c.want {
			t.Fatalf("%s: %+v %v", c.name, got, err)
		}
	}
}
