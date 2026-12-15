package pricing

import "testing"

func TestConditionKindsMatchSnapshots(t *testing.T) {
	c := DiscountSnapshot{Currency: "USD", CustomerTags: []string{"gold", "vip"}, Lines: []DiscountLine{{Variant: 5, Vendor: "V", ProductTags: []string{"blue"}}}}
	for _, tc := range []struct {
		kind, mode string
		values     []string
		want       bool
	}{
		{"customer_tag", "all", []string{"gold", "vip"}, true}, {"customer_tag", "all", []string{"vip", "absent"}, false}, {"customer_tag", "any", []string{"absent", "vip"}, true}, {"customer_tag", "none", []string{"vip"}, false}, {"customer_tag", "none", []string{"absent"}, true},
		{"vendor", "any", []string{"V"}, true}, {"vendor", "any", []string{"Z"}, false}, {"product_tag", "any", []string{"blue"}, true}, {"product_tag", "any", []string{"red"}, false}, {"variant", "any", []string{"5"}, true}, {"variant", "any", []string{"6"}, false}, {"currency", "any", []string{"USD"}, true}, {"currency", "any", []string{"CAD"}, false},
	} {
		n := Condition{Kind: tc.kind, Mode: tc.mode, Values: tc.values}
		got, err := n.matches(c)
		if err != nil || got != tc.want {
			t.Errorf("%v => %v %v", n, got, err)
		}
	}
}
