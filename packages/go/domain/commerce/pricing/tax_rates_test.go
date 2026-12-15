package pricing

import (
	"slices"
	"testing"
)

func TestNativeTaxRatesSelectBeforeShipping(t *testing.T) {
	address := TaxAddress{Country: "us", State: "ny", City: "Albany", Postcode: "10001"}
	rules := []TaxRule{
		{Rate: NativeRate{1, 10000, false}, Priority: 1, Shipping: true},
		{Rate: NativeRate{2, 20000, false}, Priority: 1, Country: "US", Shipping: true},
		{Rate: NativeRate{10, 30000, false}, Priority: 1, Country: "US", State: "NY", Cities: []string{"ALBANY"}, Postcodes: []string{"10001"}, Shipping: true},
		{Rate: NativeRate{20, 72500, false}, Priority: 1, Country: "US", State: "NY", Postcodes: []string{"10001", "99999"}},
		{Rate: NativeRate{3, 25000, true}, Priority: 2, Shipping: true},
		{Rate: NativeRate{4, 10000, false}, Priority: 3, Class: "reduced"},
	}
	for _, release := range []string{"11.2.1", "11.3.1"} {
		for _, tc := range []struct {
			addr     TaxAddress
			class    string
			shipping bool
			want     []NativeRate
		}{
			{address, "", false, []NativeRate{rules[3].Rate, rules[4].Rate}}, // two qualifying join rows beat one, despite the higher ID
			{address, "", true, []NativeRate{rules[4].Rate}},                 // ID 10 cannot replace non-shipping winner 20
			{TaxAddress{Country: "US", State: "NY", City: "Albany", Postcode: "00001"}, "", false, []NativeRate{rules[1].Rate, rules[4].Rate}},
			{address, "reduced", false, []NativeRate{rules[5].Rate}},
			{TaxAddress{}, "", false, []NativeRate{}},
		} {
			got, err := MatchNativeTaxRates(release, tc.addr, tc.class, rules, tc.shipping)
			if err != nil || got == nil || !slices.Equal(got, tc.want) {
				t.Fatalf("%s %+v: got %v, %v", release, tc, got, err)
			}
		}
	}
	if rates, err := MatchNativeTaxRates("11.3.1", address, "", nil, false); err == nil || rates != nil {
		t.Fatal("unread rate table treated as zero tax")
	}
	for _, tc := range []struct {
		country string
		want    NativeRate
	}{
		{"us", rules[1].Rate}, // country SQL is case-insensitive, ZIP+4 formatter is not
		{"US", rules[3].Rate},
		{"FR", rules[0].Rate}, // global rule needs no postcode matching
	} {
		got, err := MatchNativeTaxRates("11.3.1", TaxAddress{Country: tc.country, State: "NY", Postcode: "10001-2345"}, "", rules, false)
		if err != nil || len(got) != 2 || got[0] != tc.want {
			t.Fatalf("country %q: %v, %v", tc.country, got, err)
		}
	}
}
