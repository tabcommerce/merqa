package cel

import (
	"fmt"
	"testing"
	"time"
)

func TestEligibility(t *testing.T) {
	e, err := New()
	if err != nil {
		t.Fatal(err)
	}
	cart := Cart{Currency: "EUR", Market: "de", CustomerTags: []string{"vip"}, Lines: []Line{{Vendor: "V", Variant: 7, ProductTags: []string{"sale"}}}}
	for _, src := range []string{"1", "cart.Unknown == 3", "cart.Lines[0].Variant == '7'"} {
		if _, err := e.Compile(src); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	src := `cart.Currency == "EUR" && cart.Market == "de" && "vip" in cart.CustomerTags && cart.Lines.exists(l, l.Vendor == "V" && l.Variant == 7 && "sale" in l.ProductTags)`
	r, err := e.Compile(src)
	if err != nil || !r.Eligible(cart) {
		t.Fatalf("match: %v", err)
	}
	cached, err := e.Compile(src)
	if err != nil || cached != r {
		t.Fatal("cache miss")
	}
	for _, tc := range []struct {
		source string
		input  Cart
	}{
		{"cart.Lines[9].Variant == 1", Cart{}},
		{"cart.Lines.all(x, x.Quantity == 0)", Cart{Lines: make([]Line, 20000)}},
	} {
		r, err := e.Compile(tc.source)
		if err != nil {
			t.Fatal(err)
		}
		if r.Eligible(tc.input) {
			t.Errorf("runtime failure qualified: %s", tc.source)
		}
	}
}
func BenchmarkThousandRules(b *testing.B) {
	cart := Cart{Subtotal: 1001}
	var compile, eval time.Duration
	for b.Loop() {
		start := time.Now()
		e, err := New()
		if err != nil {
			b.Fatal(err)
		}
		rules := make([]*Rule, 1000)
		for i := range rules {
			rules[i], err = e.Compile(fmt.Sprintf("cart.Subtotal > %d", i))
			if err != nil {
				b.Fatal(err)
			}
		}
		compile += time.Since(start)
		start = time.Now()
		for _, r := range rules {
			if !r.Eligible(cart) {
				b.Fatal("unexpected rejection")
			}
		}
		eval += time.Since(start)
	}
	b.ReportMetric(float64(compile.Nanoseconds())/float64(b.N), "compile-ns/op")
	b.ReportMetric(float64(eval.Nanoseconds())/float64(b.N), "eval-ns/op")
}
