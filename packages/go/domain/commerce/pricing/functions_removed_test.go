package pricing

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// quoteForGolden is the one line that differed while the vectors were recorded: before Functions
// were removed it passed an explicit empty function-offer list as a third argument.
func quoteForGolden(c PromotionCart, rules []PromotionRule) (PromotionQuote, error) {
	return QuotePromotions(c, rules)
}

type goldenOffer struct {
	ID            int64   `json:"id"`
	Class         string  `json:"class"`
	LineMinor     []int64 `json:"line_minor"`
	OrderMinor    int64   `json:"order_minor"`
	ShippingMinor int64   `json:"shipping_minor"`
	GiftProduct   int64   `json:"gift_product"`
	GiftQuantity  int64   `json:"gift_quantity"`
	GiftMinor     int64   `json:"gift_minor"`
	BenefitMinor  int64   `json:"benefit_minor"`
}

type goldenQuote struct {
	Name          string              `json:"name"`
	Error         string              `json:"error,omitempty"`
	Applied       []goldenOffer       `json:"applied"`
	Progress      []PromotionProgress `json:"progress"`
	DeclinedGifts []int64             `json:"declined_gifts"`
	// Native is the debit the order and ledger record: line net, tax and total after the promotions.
	Native      json.RawMessage `json:"native,omitempty"`
	NativeNet   map[int64]int64 `json:"native_net,omitempty"`
	NativeError string          `json:"native_error,omitempty"`
}

func goldenScenarios() []struct {
	name  string
	cart  PromotionCart
	rules []PromotionRule
} {
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	yes, no := true, false
	lines := func() []PromotionLine {
		return []PromotionLine{
			{Key: "a", Product: 1, Variant: 11, Quantity: 2, UnitMinor: 1999, DisplaySubtotal: 3998, Collections: []int64{5}, OnSale: &no},
			{Key: "b", Product: 2, Quantity: 3, UnitMinor: 333, DisplaySubtotal: 999, Collections: []int64{6}, OnSale: &yes},
			{Key: "c", Product: 3, Quantity: 1, UnitMinor: 10000, DisplaySubtotal: 10000, Collections: []int64{}, OnSale: &no},
		}
	}
	cart := func(edit func(*PromotionCart)) PromotionCart {
		c := PromotionCart{Precision: 2, Currency: "USD", MarketPath: []string{"us"}, Codes: []string{}, IssuedAt: at, Lines: lines(), FirstOrder: &no}
		if edit != nil {
			edit(&c)
		}
		return c
	}
	rule := func(id int64, class []string, edit func(*PromotionRule)) PromotionRule {
		r := PromotionRule{PromotionCandidate: PromotionCandidate{ID: id, Method: "automatic", Currency: "USD", Combinations: class}, Title: "Rule"}
		edit(&r)
		return r
	}
	shipping := int64(795)
	return []struct {
		name  string
		cart  PromotionCart
		rules []PromotionRule
	}{
		{"no rules", cart(nil), []PromotionRule{}},
		{"order percent 12.5", cart(nil), []PromotionRule{rule(1, []string{}, func(r *PromotionRule) { r.Kind, r.Amount = "percent", 125000 })}},
		{"collection percent with a fixed cart amount", cart(nil), []PromotionRule{
			rule(1, []string{"order"}, func(r *PromotionRule) { r.Kind, r.Amount, r.Collections = "percent", 100000, []int64{5} }),
			rule(2, []string{"product"}, func(r *PromotionRule) { r.Kind, r.Amount = "fixed_cart", 500 }),
		}},
		{"best product discount per line", cart(nil), []PromotionRule{
			rule(1, []string{"product"}, func(r *PromotionRule) { r.Kind, r.Amount, r.Products = "fixed_product", 150, []int64{2, 11} }),
			rule(2, []string{"product"}, func(r *PromotionRule) { r.Kind, r.Amount, r.Collections = "percent", 333333, []int64{5, 6} }),
		}},
		{"subtotal tiers below the last step", cart(nil), []PromotionRule{rule(4, []string{}, func(r *PromotionRule) {
			r.Kind, r.Basis, r.Steps = "fixed_cart", "subtotal", []PromotionStep{{5000, 300}, {14000, 900}, {20000, 2100}}
		})}},
		{"repeat per quantity", cart(nil), []PromotionRule{rule(5, []string{}, func(r *PromotionRule) {
			r.Kind, r.Basis, r.Repeat, r.Steps = "fixed_cart", "quantity", true, []PromotionStep{{2, 111}}
		})}},
		{"buy two get one half off", cart(nil), []PromotionRule{rule(6, []string{}, func(r *PromotionRule) {
			r.Kind, r.BuyGet = "buy_x_get_y", &PromotionBuyGet{Buy: 2, Get: 1, Percent: 50}
		})}},
		{"free gift in stock", cart(func(c *PromotionCart) { c.Gifts = map[int64]PromotionGiftStock{77: {UnitMinor: 450, Available: 3}} }), []PromotionRule{rule(7, []string{}, func(r *PromotionRule) {
			r.Kind, r.MinimumQuantity, r.GiftProduct, r.GiftQuantity = "free_gift", 3, 77, 2
		})}},
		{"free shipping with an order percent", cart(func(c *PromotionCart) { c.ShippingMinor = &shipping }), []PromotionRule{
			rule(8, []string{"order"}, func(r *PromotionRule) { r.Kind = "free_shipping" }),
			rule(9, []string{"shipping"}, func(r *PromotionRule) { r.Kind, r.Amount = "percent", 50000 }),
		}},
		{"entered code before an exclusive automatic", cart(func(c *PromotionCart) { c.Codes = []string{"WELCOME"} }), []PromotionRule{
			rule(10, []string{}, func(r *PromotionRule) { r.Kind, r.Amount = "percent", 200000 }),
			rule(11, []string{}, func(r *PromotionRule) { r.Method, r.Code, r.Kind, r.Amount = "code", "welcome", "fixed_cart", 1234 }),
		}},
		{"sequential percents", cart(func(c *PromotionCart) { c.Sequential = true }), []PromotionRule{
			rule(12, []string{"order", "product"}, func(r *PromotionRule) { r.Kind, r.Amount, r.Collections = "percent", 250000, []int64{5} }),
			rule(13, []string{"order", "product"}, func(r *PromotionRule) { r.Kind, r.Amount = "percent", 100000 }),
		}},
		{"sale items excluded", cart(nil), []PromotionRule{rule(14, []string{}, func(r *PromotionRule) {
			r.Kind, r.Amount, r.ExcludeSale, r.MinimumSubtotal = "percent", 150000, true, 10000
		})}},
		{"other market", cart(nil), []PromotionRule{rule(15, []string{}, func(r *PromotionRule) { r.Kind, r.Amount, r.Markets = "percent", 150000, []string{"ca"} })}},
		{"unknown membership refuses the quote", cart(func(c *PromotionCart) { c.Lines[0].Collections = nil }), []PromotionRule{rule(16, []string{}, func(r *PromotionRule) {
			r.Kind, r.Amount, r.Collections = "percent", 150000, []int64{5}
		})}},
	}
}

// The promotion quote and the native debit computed from it are byte-for-byte what they were
// before the Functions path was cut out of QuotePromotions. The vectors in
// testdata/promotions_without_functions.golden.json were recorded with this file on the tree that
// still had Functions (5b09ef4a2), where quoteForGolden passed an empty function-offer list.
func TestQuotesMatchTheGoldenVectorsWithoutFunctions(t *testing.T) {
	const path = "testdata/promotions_without_functions.golden.json"
	var got []goldenQuote
	for _, s := range goldenScenarios() {
		out := goldenQuote{Name: s.name, Applied: []goldenOffer{}, Progress: []PromotionProgress{}, DeclinedGifts: []int64{}}
		q, err := quoteForGolden(s.cart, s.rules)
		if err != nil {
			out.Error = err.Error()
			got = append(got, out)
			continue
		}
		for _, o := range q.Applied {
			out.Applied = append(out.Applied, goldenOffer{o.ID, o.Class, o.LineMinor, o.OrderMinor, o.ShippingMinor, o.GiftProduct, o.GiftQuantity, o.GiftMinor, o.BenefitMinor})
		}
		out.Progress = append(out.Progress, q.Progress...)
		out.DeclinedGifts = append(out.DeclinedGifts, q.DeclinedGifts...)
		native := NativeCart{MarketDecimals: &s.cart.Precision, Inclusive: true}
		for _, l := range s.cart.Lines {
			native.Lines = append(native.Lines, NativeLine{UnitMinor: l.UnitMinor, Quantity: l.Quantity, Rates: []NativeRate{{1, 80000, false}, {2, 12500, true}}})
		}
		amounts, net, err := PriceNativeAfterPromotions(native, q)
		if err != nil {
			out.NativeError = err.Error()
		} else {
			if out.Native, err = json.Marshal(amounts); err != nil {
				t.Fatal(err)
			}
			out.NativeNet = net
		}
		got = append(got, out)
	}
	encoded, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	if os.Getenv("PRICING_RECORD_GOLDEN") == "1" {
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, encoded) {
		t.Fatalf("quotes differ from the vectors recorded before Functions were removed:\n%s", encoded)
	}
	applied := 0
	for _, q := range got {
		applied += len(q.Applied)
	}
	if applied < 12 {
		t.Fatalf("the vectors apply only %d offers: the scenarios no longer exercise the rules", applied)
	}
}
