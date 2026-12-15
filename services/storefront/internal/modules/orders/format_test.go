package orders

import (
	"testing"

	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
)

// s6 regression follow-up: the account's order list wrote total_formatted as "€1239.40" on a German page;
// it now reads as the theme prints prices in the shopper's language.
func TestFormatFollowsTheLocale(t *testing.T) {
	for _, c := range []struct{ locale, want string }{
		{"de_DE", "1.239,40 €"}, {"zh_CN", "€1,239.40"}, {"en_US", "€1,239.40"}, {"", "€1,239.40"},
	} {
		if got := Format(123940, "EUR", 2, c.locale); got != c.want {
			t.Errorf("Format in %q = %q, want %q", c.locale, got, c.want)
		}
	}
}

// The order pages show a built-in payment method in the shopper's language, and a variant by its own
// title with no English label.
func TestReceivedOrderReadsInTheShopperLanguage(t *testing.T) {
	o := &Order{NativeOrderRow: sqlc.NativeOrderRow{ID: 1, Number: "1", Currency: "EUR", PriceDecimals: 2, TotalAmount: "75.11",
		PaymentMethod: "cod", PaymentMethodTitle: "Cash on delivery"}}
	for _, c := range []struct{ locale, title string }{{"de_DE", "Nachnahme"}, {"zh_CN", "货到付款"}, {"en_US", "Cash on delivery"}} {
		if got := o.Received(c.locale).PaymentMethodTitle; got != c.title {
			t.Errorf("payment method in %s = %q, want %q", c.locale, got, c.title)
		}
	}
	o.PaymentMethodTitle = "Barzahlung im Laden"
	if got := o.Received("zh_CN").PaymentMethodTitle; got != "Barzahlung im Laden" {
		t.Errorf("a merchant's own title became %q", got)
	}
	line := o.Line(sqlc.NativeOrderLinesRow{Title: "Linen Shirt", VariantTitle: "M / Sand", Quantity: 1, SubtotalNet: "70.21", TotalNet: "70.21"})
	if len(line.Attributes) != 1 || line.Attributes[0].Name != "" || line.Attributes[0].Value != "M / Sand" {
		t.Errorf("variant attributes = %+v, want the variant title alone", line.Attributes)
	}
}
