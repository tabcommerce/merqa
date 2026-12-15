package merchantfeed

import "testing"

func TestOfferRuleValidation(t *testing.T) {
	cases := []struct {
		name string
		rule OfferRule
		ok   bool
	}{
		{"merqa default", OfferRule{Base: "id"}, true},
		{"google for woocommerce", OfferRule{Base: "id", Prefix: "gla_"}, true},
		{"sku with suffix", OfferRule{Base: "sku", Suffix: "-de"}, true},
		{"sku or id", OfferRule{Base: "sku_or_id", Prefix: "x"}, true},
		{"sku and id", OfferRule{Base: "sku_and_id"}, true},
		{"former sku_id name", OfferRule{Base: "sku_id"}, false},
		{"custom field inherited", OfferRule{Base: "meta", Key: "_gtin_code", Inherit: true}, true},
		{"unknown base", OfferRule{Base: "title"}, false},
		{"field without key", OfferRule{Base: "meta"}, false},
		{"key outside a field rule", OfferRule{Base: "sku", Key: "_x"}, false},
		{"inherit outside a field rule", OfferRule{Base: "id", Inherit: true}, false},
		{"prefix with space", OfferRule{Base: "id", Prefix: "my shop"}, false},
		{"prefix too long", OfferRule{Base: "id", Prefix: "abcdefghijabcdefghijabcdefghijabc"}, false},
		{"key with sql", OfferRule{Base: "meta", Key: "a' OR 1"}, false},
	}
	for _, c := range cases {
		if got := c.rule.Valid(); got != c.ok {
			t.Errorf("%s: Valid()=%v, want %v", c.name, got, c.ok)
		}
	}
	if !(OfferRule{Base: "id"}).Default() || (OfferRule{Base: "id", Prefix: "gla_"}).Default() {
		t.Fatal("only the bare product ID rule is Merqa's default")
	}
	if id, ok := (OfferRule{Base: "id", Prefix: "gla_"}).ForID(57); !ok || id != "gla_57" {
		t.Fatalf("ForID = %q %v", id, ok)
	}
	if _, ok := (OfferRule{Base: "sku"}).ForID(57); ok {
		t.Fatal("a SKU rule cannot be computed from an ID")
	}
	if a, b := (OfferRule{Base: "id", Prefix: "gla_"}).Ident(), (OfferRule{Base: "id", Suffix: "gla_"}).Ident(); a == b {
		t.Fatal("prefix and suffix must give different keys")
	}
}

func TestNormalizeOfferID(t *testing.T) {
	cases := []struct {
		in, out string
		ok      bool
	}{
		{"57", "57", true},
		{"  AB  12 ", "AB 12", true},
		{"gla_57", "gla_57", true},
		{"Tröja-1", "Tröja-1", true},
		{"", "", false},
		{"   ", "", false},
		{"a\x00b", "", false},
		{"a\tb", "a b", true},
		{"12345678901234567890123456789012345678901234567890", "12345678901234567890123456789012345678901234567890", true},
		{"123456789012345678901234567890123456789012345678901", "", false},
	}
	for _, c := range cases {
		got, ok := NormalizeOfferID(c.in)
		if ok != c.ok || got != c.out {
			t.Errorf("NormalizeOfferID(%q) = %q %v, want %q %v", c.in, got, ok, c.out, c.ok)
		}
	}
	if !ValidOfferID("gla_57") || ValidOfferID(" gla_57") || ValidOfferID("") {
		t.Fatal("ValidOfferID accepts only normalized IDs")
	}
}
