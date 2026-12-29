package business

import "testing"

func TestCompanyFixedDestination(t *testing.T) {
	for _, tc := range []struct {
		country, state, city, postcode string
		valid                          bool
	}{
		{"US", "IL", "Chicago", "", false},
		{"US", "IL", "Chicago", "1234", false},
		{"US", "", "Chicago", "60601", false},
		{"US", "ZZ", "Chicago", "60601", false},
		{"US", "IL", "Chicago", "60601-1020", true},
		{"DE", "", "Berlin", "", false},
		{"DE", "", "Berlin", "10115", true},
		{"CA", "ON", "Ottawa", "k1a 0b1", true},
		{"AE", "Dubai", "", "", true},
		{"US", "IL", "", "60601", false},
	} {
		a := map[string]string{"address_1": "1 Main", "country": tc.country, "city": tc.city, "state": tc.state, "postcode": tc.postcode}
		p := CompanyPurchasing{Buyers: map[string]string{}, Address: a}
		_, ok := p.Validate()
		if ok != tc.valid || ValidCompanyAddress(a, true) != tc.valid {
			t.Errorf("%+v: fixed address allowed=%v", tc, ok)
		}
		if !ValidCompanyAddress(a, false) {
			t.Fatal("existing addresses must stay readable for correction")
		}
	}
	p := CompanyPurchasing{Buyers: map[string]string{}, Address: map[string]string{"country": "US", "city": "Chicago", "address_1": "1 Main"}, Flexible: true}
	if _, ok := p.Validate(); !ok {
		t.Fatal("one-time shipping can fill a missing postcode")
	}
}
