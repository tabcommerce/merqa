package pricing

import "testing"

func TestRefundRemainders(t *testing.T) {
	for _, d := range []int{0, 2, 3, 4, 6} {
		pair := MoneyPair{Currency: "EUR", Decimals: d, ShopCurrency: "USD", ShopDecimals: d, Rate: "0.8"}
		var sum int64
		for i := int64(0); i < 3; i++ {
			n, err := pair.RefundMinor(i, 1)
			if err != nil {
				t.Fatal(err)
			}
			sum += n
		}
		if sum != 4 {
			t.Fatalf("precision %d: got %d", d, sum)
		}
	}
	pair := MoneyPair{Currency: "EUR", Decimals: 2, ShopCurrency: "USD", ShopDecimals: 3, Rate: "0.8"}
	if n, err := pair.RefundMinor(0, 801); err != nil || n != 10013 {
		t.Fatalf("converted %d, %v", n, err)
	}
	for _, rate := range []string{"", "0", "-2", "1/2", "NaN"} {
		pair.Rate = rate
		if _, err := pair.RefundMinor(0, 1); err == nil {
			t.Errorf("accepted %q", rate)
		}
	}
}

func TestComponentMinorRounding(t *testing.T) {
	for _, tc := range []struct {
		places, shop                        int
		rate                                string
		first, second, wantFirst, wantTotal int64
	}{
		{2, 2, "2", 1, 1, 1, 1},
		{0, 3, "8", 1, 2, 125, 375},
		{4, 0, "1", 4999, 1, 0, 1},
		{6, 2, "1", 5000, 5000, 1, 1},
		{2, 2, "2.000000000001", 1, 1, 0, 1},
	} {
		p := MoneyPair{Currency: "CAD", ShopCurrency: "USD", Decimals: tc.places, ShopDecimals: tc.shop, Rate: tc.rate}
		a, err := p.RefundMinor(0, tc.first)
		if err != nil || a != tc.wantFirst {
			t.Fatalf("%+v first posting: %d %v", tc, a, err)
		}
		b, err := p.RefundMinor(tc.first, tc.second)
		if err != nil || a+b != tc.wantTotal {
			t.Fatalf("%+v cumulative postings: %d + %d %v", tc, a, b, err)
		}
	}
}
