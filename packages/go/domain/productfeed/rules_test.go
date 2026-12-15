package productfeed

import (
	"testing"

	"tabcommerce.io/domain/merchantfeed"
)

func TestEffectiveRule(t *testing.T) {
	for _, kind := range []string{"sku_and_id", "sku_or_id"} {
		if r, ok := KnownRule(kind); !ok || r.Base != kind {
			t.Fatal(kind, r)
		}
	}
	r := Rules{}
	sku := merchantfeed.OfferRule{Base: "sku"}
	if got := r.Effective("meta"); !got.Default() {
		t.Fatal(got)
	}
	r[""] = sku
	r["meta"] = merchantfeed.DefaultOfferRule
	if got := r.Effective("google"); got != sku {
		t.Fatal(got)
	}
	if got := r.Effective("meta"); !got.Default() {
		t.Fatal(got)
	}
}
