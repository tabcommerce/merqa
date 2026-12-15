package pricing

import "testing"

func TestFreeShippingRestrictedToZonesAndMethods(t *testing.T) {
	for _, tc := range []struct {
		z, m string
		cut  int64
	}{{"us", "ground", 80}, {"eu", "ground", 0}, {"us", "air", 0}} {
		q := quoteActions(t, actionCart(1), CartAction{Kind: "shipping_offer", Zones: []string{tc.z}, Methods: []string{tc.m}})
		if tc.cut == 0 {
			if len(q.Allocations) != 0 {
				t.Fatal(q)
			}
			continue
		}
		if q.Allocations[0].ShippingMinor != tc.cut {
			t.Fatal(q)
		}
	}
}
