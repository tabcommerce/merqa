package cart

import (
	"fmt"
	"testing"

	"tabcommerce.io/storefront/internal/modules/markets"
	"tabcommerce.io/storefront/internal/storeapi"
)

var berlin = map[string]any{"country": "DE", "postcode": "10115", "city": "Berlin", "address_1": "Platz 1", "first_name": "Ada", "last_name": "Beispiel", "email": "buyer@example.test"}

// germanShop enters prices without tax and, as an EU market does by default, shows them with 19% VAT.
// Delivery is 4.90 before tax. WELCOME10 takes 10% off; spending 50.00 earns a Canvas Tote.
func germanShop(t *testing.T) (s shop, shirt, tote int64) {
	t.Helper()
	s = newShop(t)
	s.Markets(`[{"id":"de","primary":true,"countries":["DE"],"currency":"EUR","currency_decimals":2,"rate":"1","rounding":"none","languages":["de_DE"]}]`)
	s.Exec(`UPDATE commerce.store_settings SET base_country='DE',currency='EUR'`)
	s.TaxRate("DE", "", "", "19", 1, false, true)
	s.FlatShipping("de", "Standard", "4.90")
	shirt = s.Product("Linen Shirt", "linen-shirt", "59")
	tote = s.Variant(s.Variable("Canvas Tote", "canvas-tote", "Colour", "Natural"), "Natural", "19", "publish")
	s.DiscountRule("WELCOME10", "Welcome 10%", saveTen)
	s.Exec(`INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES('Free tote over €50','automatic','active','2000-01-01',$1::jsonb)`,
		fmt.Sprintf(`{"version":2,"action":{"kind":"spend_get","threshold":5000,"basis":"after","gift_variant":%d,"get":1}}`, tote))
	return s, shirt, tote
}

// shownSum is what the summary's rows add up to: subtotal, less every discount row, plus delivery, plus
// tax when the amounts above do not include it.
func shownSum(c storeapi.Cart) (sum, discounts int64) {
	for _, d := range c.Discounts {
		discounts += d.Amount
	}
	sum = c.Subtotal - discounts + c.ShippingTotal
	if !c.TaxIncluded {
		sum += c.TaxTotal
	}
	return sum, discounts
}

// N-3: with tax-inclusive display every row of the summary is on the same basis, so the rows add up to
// the total and the discount rows add up to the discount total.
func TestDiscountRowsFollowTheCartTaxDisplay(t *testing.T) {
	s, shirt, _ := germanShop(t)
	v := Visit{Host: "shop.test", Market: "de", Locale: "de_DE"}
	c, token, err := s.svc.Cart(t.Context(), v, Change{Add: shirt, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	// The cart page before any code: 70.21 + 22.61 - 22.61.
	if len(c.Items) != 2 || !c.Items[1].IsGift || !c.TaxIncluded || c.Subtotal != 9282 || c.DiscountTotal != 2261 || len(c.Discounts) != 1 || c.Discounts[0].Amount != 2261 || c.Total != 7021 {
		t.Fatalf("cart with its gift: %+v", c)
	}
	if _, _, err = s.svc.Cart(t.Context(), v, Change{ApplyCode: "WELCOME10"}); err != nil {
		t.Fatal(err)
	}
	q, _, err := s.svc.UpdateCustomer(t.Context(), v, storeapi.CustomerInput{BillingAddress: berlin, ShippingAddress: berlin})
	if err != nil {
		t.Fatal(err)
	}
	c = &q.Cart
	// Shirt 59.00 -> 70.21 shown, 10% off leaves 53.10 -> 63.19: the code is worth 7.02 shown (5.90 before tax).
	// The tote is 19.00 -> 22.61 shown and free. Delivery 4.90 -> 5.83. Tax 10.09 + 0.93.
	if c.Subtotal != 9282 || c.Items[0].Subtotal != 7021 || c.Items[0].Total != 6319 || c.Items[1].Subtotal != 2261 || c.Items[1].Total != 0 ||
		c.ShippingTotal != 583 || c.TaxTotal != 1102 || c.Total != 6902 || c.DiscountTotal != 2963 {
		t.Fatalf("amounts: %+v", c)
	}
	byTitle := map[string]int64{}
	for _, d := range c.Discounts {
		byTitle[d.Title] = d.Amount
	}
	if len(c.Discounts) != 2 || byTitle["Welcome 10%"] != 702 || byTitle["Free tote over €50"] != 2261 {
		t.Fatalf("discount rows: %+v", c.Discounts)
	}
	if sum, discounts := shownSum(*c); sum != c.Total || discounts != c.DiscountTotal {
		t.Fatalf("rows add up to %d (discounts %d), total %d (discounts %d)", sum, discounts, c.Total, c.DiscountTotal)
	}

	// The order keeps the basis the shopper saw, and each discount with its own tax.
	if _, err = s.submit2(t, v, berlin, c.Total); err != nil {
		t.Fatal(err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders WHERE prices_include_tax AND total_amount=69.02 AND tax_total=11.02
		AND round(discount_total+discount_tax,2)=29.63 AND round(shipping_total+shipping_tax,2)=5.83
		AND round(subtotal_amount+(SELECT sum(subtotal_tax) FROM commerce.order_lines l WHERE l.order_id=orders.id),2)=92.82`); n != 1 {
		t.Fatal("the order does not show what the checkout showed")
	}
	// The order-received and account pages read the same order: the amounts the checkout showed.
	var id int64
	var key string
	if err = s.DB.QueryRow(t.Context(), `SELECT id, order_key FROM commerce.orders`).Scan(&id, &key); err != nil {
		t.Fatal(err)
	}
	received, err := s.svc.OrderReceived(t.Context(), s.ID, Customer{}, markets.Selection{Locale: "de_DE"}, id, key, "buyer@example.test")
	if err != nil || received.Order == nil {
		t.Fatal(received, err)
	}
	if got := received.Order.Totals; got.Subtotal != 9282 || got.Discount != 2963 || got.Shipping != 583 || got.Tax != 1102 || got.Total != 6902 ||
		got.Subtotal-got.Discount+got.Shipping != got.Total || !received.Order.TaxIncluded || received.Order.LineItems[0].Total != 6319 || received.Order.LineItems[1].Subtotal != 2261 {
		t.Fatalf("received order: %+v %+v", got, received.Order.LineItems)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.order_discounts WHERE (title='Welcome 10%' AND discount_amount=5.90 AND discount_tax=1.12)
		OR (title='Free tote over €50' AND discount_amount=19.00 AND discount_tax=3.61)`); n != 2 {
		t.Fatal("the order's discounts do not carry their tax")
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders o WHERE round(o.discount_total+o.discount_tax,2)=(SELECT round(sum(d.discount_amount+d.discount_tax),2) FROM commerce.order_discounts d WHERE d.order_id=o.id)`); n != 1 {
		t.Fatal("the order's discounts do not add up to its discount total")
	}
}

// The same cart shown without tax keeps the amounts before tax; the rows still add up.
func TestDiscountRowsWithoutTaxInTheDisplay(t *testing.T) {
	s, shirt, _ := germanShop(t)
	s.Exec(`UPDATE commerce.store_settings SET checkout_settings = jsonb_set(checkout_settings, '{taxes}', '{"display_shop":"excl","display_cart":"excl"}')`)
	v := Visit{Host: "shop.test", Market: "de", Locale: "de_DE"}
	_, token, err := s.svc.Cart(t.Context(), v, Change{Add: shirt, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	if _, _, err = s.svc.Cart(t.Context(), v, Change{ApplyCode: "WELCOME10"}); err != nil {
		t.Fatal(err)
	}
	q, _, err := s.svc.UpdateCustomer(t.Context(), v, storeapi.CustomerInput{BillingAddress: berlin, ShippingAddress: berlin})
	if err != nil {
		t.Fatal(err)
	}
	c := q.Cart
	if c.TaxIncluded || c.Subtotal != 7800 || c.DiscountTotal != 2490 || c.ShippingTotal != 490 || c.TaxTotal != 1102 || c.Total != 6902 || len(c.Discounts) != 2 {
		t.Fatalf("amounts: %+v", c)
	}
	if sum, discounts := shownSum(c); sum != c.Total || discounts != c.DiscountTotal {
		t.Fatalf("rows add up to %d (discounts %d), total %d (discounts %d)", sum, discounts, c.Total, c.DiscountTotal)
	}
	if _, err = s.submit2(t, v, berlin, c.Total); err != nil {
		t.Fatal(err)
	}
	if n := s.Count(`SELECT count(*) FROM commerce.orders WHERE NOT prices_include_tax AND total_amount=69.02 AND discount_total=24.90`); n != 1 {
		t.Fatal("the order does not keep the display without tax")
	}
}

// Prices entered with tax and shown with tax: nothing is restated, and the rows add up as before.
func TestDiscountRowsWithPricesEnteredWithTax(t *testing.T) {
	s, shirt, _ := germanShop(t)
	s.Exec(`UPDATE commerce.store_settings SET prices_include_tax=true`)
	v := Visit{Host: "shop.test", Market: "de", Locale: "de_DE"}
	_, token, err := s.svc.Cart(t.Context(), v, Change{Add: shirt, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	if _, _, err = s.svc.Cart(t.Context(), v, Change{ApplyCode: "WELCOME10"}); err != nil {
		t.Fatal(err)
	}
	q, _, err := s.svc.UpdateCustomer(t.Context(), v, storeapi.CustomerInput{BillingAddress: berlin, ShippingAddress: berlin})
	if err != nil {
		t.Fatal(err)
	}
	c := q.Cart
	// 59.00 and 19.00 already carry their tax: 10% is 5.90, the tote 19.00.
	if !c.TaxIncluded || c.Subtotal != 7800 || c.DiscountTotal != 2490 || len(c.Discounts) != 2 || c.Items[0].Total != 5310 {
		t.Fatalf("amounts: %+v", c)
	}
	if sum, discounts := shownSum(c); sum != c.Total || discounts != c.DiscountTotal {
		t.Fatalf("rows add up to %d (discounts %d), total %d (discounts %d)", sum, discounts, c.Total, c.DiscountTotal)
	}
}

func (s shop) submit2(t *testing.T, v Visit, address map[string]any, total int64) (*storeapi.Result, error) {
	t.Helper()
	out, _, err := s.svc.Submit(t.Context(), v, storeapi.SubmitInput{BillingAddress: address, ShippingAddress: address, PaymentMethod: "cod", ExpectedTotal: total})
	return out, err
}

// A promotion that pays for delivery takes its saving off the delivery row, not off the rows again: the
// delivery row shows what is left to pay, the discount row names the offer with nothing more to subtract,
// and shipping_amount says what the offer was worth on the cart's basis. The charge was never wrong;
// the rows were. The order keeps the saving split into its amount before tax and its tax.
func TestDeliveryDiscountIsCountedOnce(t *testing.T) {
	for _, c := range []struct {
		name                           string
		taxes                          string
		definition                     string
		subtotal, shipping, tax, total int64
		worth                          int64
		recorded                       string
	}{
		// 59.00 + 19% = 70.21; delivery 4.90 + 19% = 5.83.
		{"free, shown with tax", `{}`, `{"version":1,"action":{"kind":"free_shipping"}}`, 7021, 0, 1121, 7021, 583, "4.90/0.93"},
		{"free, shown without tax", `{"display_shop":"excl","display_cart":"excl"}`, `{"version":1,"action":{"kind":"free_shipping"}}`, 5900, 0, 1121, 7021, 490, "4.90/0.93"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, shirt, _ := germanShop(t)
			s.Exec(`DELETE FROM commerce.discounts WHERE method='automatic'`)
			s.Exec(`UPDATE commerce.store_settings SET checkout_settings = jsonb_set(checkout_settings, '{taxes}', $1::jsonb)`, c.taxes)
			s.Exec(`INSERT INTO commerce.discounts(title,method,status,starts_at,definition) VALUES('Free delivery','automatic','active','2000-01-01',$1::jsonb)`, c.definition)
			v := Visit{Host: "shop.test", Market: "de", Locale: "de_DE"}
			_, token, err := s.svc.Cart(t.Context(), v, Change{Add: shirt, Quantity: 1})
			if err != nil {
				t.Fatal(err)
			}
			v.Token = token
			q, _, err := s.svc.UpdateCustomer(t.Context(), v, storeapi.CustomerInput{BillingAddress: berlin, ShippingAddress: berlin})
			if err != nil {
				t.Fatal(err)
			}
			got := q.Cart
			if got.Subtotal != c.subtotal || got.ShippingTotal != c.shipping || got.TaxTotal != c.tax || got.Total != c.total || got.DiscountTotal != 0 ||
				len(got.Discounts) != 1 || got.Discounts[0].Title != "Free delivery" || got.Discounts[0].Amount != 0 || got.Discounts[0].ShippingAmount != c.worth {
				t.Fatalf("%s: %+v", c.name, got)
			}
			if sum, discounts := shownSum(got); sum != got.Total || discounts != got.DiscountTotal {
				t.Fatalf("%s: rows add up to %d (discounts %d), total %d (discounts %d)", c.name, sum, discounts, got.Total, got.DiscountTotal)
			}
			if _, err = s.submit2(t, v, berlin, got.Total); err != nil {
				t.Fatal(err)
			}
			var recorded string
			if err = s.DB.QueryRow(t.Context(), `SELECT round(d.discount_amount,2)::text||'/'||round(d.discount_tax,2)::text FROM commerce.order_discounts d JOIN commerce.orders o ON o.id=d.order_id
			WHERE o.total_amount=70.21 AND o.shipping_total=0 AND o.shipping_tax=0 AND o.tax_total=11.21`).Scan(&recorded); err != nil || recorded != c.recorded {
				t.Fatalf("%s: recorded %q %v", c.name, recorded, err)
			}
		})
	}
}

// A code and a delivery offer together: each row is on the cart's basis and every amount is counted once.
func TestDeliveryDiscountBesideACode(t *testing.T) {
	s, shirt, _ := germanShop(t)
	s.Exec(`DELETE FROM commerce.discounts WHERE method='automatic'`)
	s.Exec(`INSERT INTO commerce.discounts(title,method,status,starts_at,combinable,definition) VALUES('Free delivery','automatic','active','2000-01-01',true,'{"version":1,"action":{"kind":"free_shipping"}}')`)
	s.Exec(`UPDATE commerce.discounts SET combinable=true`)
	v := Visit{Host: "shop.test", Market: "de", Locale: "de_DE"}
	_, token, err := s.svc.Cart(t.Context(), v, Change{Add: shirt, Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	v.Token = token
	if _, _, err = s.svc.Cart(t.Context(), v, Change{ApplyCode: "WELCOME10"}); err != nil {
		t.Fatal(err)
	}
	q, _, err := s.svc.UpdateCustomer(t.Context(), v, storeapi.CustomerInput{BillingAddress: berlin, ShippingAddress: berlin})
	if err != nil {
		t.Fatal(err)
	}
	c := q.Cart
	var merchandise, delivery int64
	for _, d := range c.Discounts {
		merchandise += d.Amount
		delivery += d.ShippingAmount
	}
	// 70.21 - 7.02 = 63.19 and nothing for delivery, which was 5.83.
	if len(c.Discounts) != 2 || c.Subtotal != 7021 || merchandise != 702 || c.DiscountTotal != 702 || delivery != 583 || c.ShippingTotal != 0 || c.Total != 6319 {
		t.Fatalf("amounts: %+v", c)
	}
	if sum, _ := shownSum(c); sum != c.Total {
		t.Fatalf("rows add up to %d, total %d", sum, c.Total)
	}
}
