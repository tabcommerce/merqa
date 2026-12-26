package orders

import (
	"errors"
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestManualOrderIsPricedAndReservesStock(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	save := func(in ManualInput) ManualOutcome {
		t.Helper()
		if in.Key == "" {
			in.Key = uuid.NewString()
		}
		out, err := s.svc.SaveManual(ctx, s.actor, in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	orders := func() int { return s.count(`SELECT count(*) FROM commerce.orders WHERE true`) }

	// A pending order: priced by the store's tax rules, with the merchant's shipping, and its stock taken.
	shipping := []ManualShippingLine{{MethodTitle: "Courier", Amount: "4.99", Tax: "0.95"}}
	out := save(ManualInput{Order: ManualOrder{Status: "pending", Billing: german, Shipping: german, CustomerNote: "Ring twice",
		LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 2}, {ProductID: s.ebook, Quantity: 1}}, ShippingLines: &shipping}})
	if out.Status != "saved" || out.ID < 1 {
		t.Fatalf("%+v", out)
	}
	o := s.order(out.ID)
	if o.Status != "pending" || o.Currency != "EUR" || o.Subtotal != "45.00" || o.ShippingTotal != "4.99" || o.TotalTax != "9.50" || o.Total != "59.49" ||
		o.CustomerNote != "Ring twice" || !o.PricesIncludeTax || o.ManualDraft || o.CreatedVia != "admin" || o.Number != ref(out.ID) {
		t.Fatalf("order: %+v", o)
	}
	if len(o.LineItems) != 2 || o.LineItems[0].Subtotal != "40.00" || o.LineItems[0].TotalTax != "7.60" || o.LineItems[0].SKU != "SHIRT" ||
		o.LineItems[1].Total != "5.00" || o.LineItems[1].TotalTax != "0.95" || len(o.ShippingLines) != 1 || o.ShippingLines[0].MethodTitle != "Courier" || o.ShippingLines[0].TotalTax != "0.95" {
		t.Fatalf("lines: %+v %+v", o.LineItems, o.ShippingLines)
	}
	if got := s.balance(s.shirt, 12); got != 6 {
		t.Fatalf("stock after the order: %d", got)
	}
	if n := s.count(`SELECT count(*) FROM commerce.orders WHERE id=$1 AND source='admin' AND funds_state='unpaid' AND stock_state='reduced' AND order_key<>''`, out.ID); n != 1 {
		t.Fatal("the order's state is not an unpaid Admin order holding stock")
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_lines WHERE order_id=$1 AND owner_id=$2 AND deducted_qty=2 AND unit_price=20
		AND taxes_by_rate->0->>'name'='VAT' AND (taxes_by_rate->0->>'total')::numeric=7.6`, out.ID, s.shirt); n != 1 {
		t.Fatal("the tracked line does not record its unit price, its tax by rate and what it took out of stock")
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_fulfillment_plans WHERE order_id=$1 AND owner_id=$2 AND location_id=12 AND quantity=2 AND NOT backorder`, out.ID, s.shirt); n != 1 {
		t.Fatal("the order's plan does not ship the tracked line from its location")
	}
	if n := s.count(`SELECT count(*) FROM commerce.stock_movements WHERE reference_kind='order' AND reference_id=$1 AND reason='order_placed'
		AND owner_id=$2 AND location_id=12 AND before_balance=8 AND after_balance=6 AND delta=-2 AND owner_total=6`, ref(out.ID), s.shirt); n != 1 {
		t.Fatal("the stock ledger does not record the order's decrement")
	}

	// What the store cannot fulfil or price is declined whole: no order, no stock taken.
	before := orders()
	for name, in := range map[string]ManualOrder{
		"more than is in stock": {Status: "pending", LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 7}}},
		"out of stock":          {Status: "pending", LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}, {ProductID: s.mug, Quantity: 1}}},
		"unknown product":       {Status: "pending", LineItems: []ManualLine{{ProductID: s.shirt + 100000, Quantity: 1}}},
		"unknown variant":       {Status: "pending", LineItems: []ManualLine{{ProductID: s.shirt, VariationID: 424242, Quantity: 1}}},
		"unknown customer":      {Status: "pending", CustomerID: 424242, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}},
		"a discount code":       {Status: "pending", LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}, CouponLines: []ManualCoupon{{Code: "SAVE"}}},
	} {
		in.Billing, in.Shipping = german, german
		if out := save(ManualInput{Order: in}); out.Status != "failed" || out.Message == "" {
			t.Errorf("%s: %+v", name, out)
		}
	}
	if orders() != before || s.balance(s.shirt, 12) != 6 {
		t.Fatalf("a declined order left something behind: %d orders, stock %d", orders(), s.balance(s.shirt, 12))
	}
	for name, in := range map[string]ManualInput{
		"no key":      {Key: "nope", Order: ManualOrder{Status: "pending", LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}},
		"paid status": {Order: ManualOrder{Status: "processing", LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}},
		"no items":    {Order: ManualOrder{Status: "pending"}},
		"no version":  {ID: out.ID, Order: ManualOrder{Status: "pending", LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}},
	} {
		if in.Key == "" {
			in.Key = uuid.NewString()
		}
		if _, err := s.svc.SaveManual(ctx, s.actor, in); !errors.Is(err, ErrManualInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A draft takes no stock, reads back as the form that wrote it, and takes its stock when it is placed.
	draft := save(ManualInput{Order: ManualOrder{Status: "checkout-draft", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 3}}, ShippingLines: &shipping}})
	if draft.Status != "saved" || s.balance(s.shirt, 12) != 6 {
		t.Fatalf("draft: %+v, stock %d", draft, s.balance(s.shirt, 12))
	}
	form, err := s.svc.ManualDraft(ctx, s.actor.StoreID, draft.ID)
	if err != nil || form.Order.Status != "checkout-draft" || len(form.Order.LineItems) != 1 || form.Order.LineItems[0].Quantity != 3 || form.Order.ShippingLines == nil ||
		(*form.Order.ShippingLines)[0].Amount != "4.99" || form.Order.Billing.Email != "ada@example.test" || len(form.Version) != 64 {
		t.Fatalf("draft form: %+v %v", form, err)
	}
	if o := s.order(draft.ID); !o.ManualDraft || o.Total != "77.34" {
		t.Fatalf("draft order: %+v", o)
	}
	// Drafts are the Admin's own and stay out of the order list until they are placed.
	if rows, _, err := s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 1, PerPage: 25}); err != nil || len(rows) != 1 {
		t.Fatalf("the list shows %d orders: %v", len(rows), err)
	}
	if rows, _, err := s.svc.List(ctx, s.actor.StoreID, ListQuery{Page: 1, PerPage: 25, Status: "checkout-draft"}); err != nil || len(rows) != 1 || rows[0].ID != draft.ID {
		t.Fatalf("the draft list: %+v %v", rows, err)
	}
	// Placing it keeps the draft's shipping (the list was omitted) and takes the stock.
	placed := save(ManualInput{ID: draft.ID, ExpectedVersion: form.Version, Order: ManualOrder{Status: "pending", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 4}}}})
	if placed.Status != "saved" || placed.ID != draft.ID || s.balance(s.shirt, 12) != 2 {
		t.Fatalf("placed draft: %+v, stock %d", placed, s.balance(s.shirt, 12))
	}
	if o := s.order(draft.ID); o.Status != "pending" || o.ManualDraft || o.Total != "101.14" || o.ShippingTotal != "4.99" || o.LineItems[0].Quantity != 4 {
		t.Fatalf("placed order: %+v", o)
	}
	// A placed order is no longer a draft to rewrite.
	if _, err := s.svc.ManualDraft(ctx, s.actor.StoreID, draft.ID); err == nil {
		t.Fatal("a placed order still reads as a draft")
	}
	again := save(ManualInput{ID: draft.ID, ExpectedVersion: s.version(draft.ID), Order: ManualOrder{Status: "pending", Billing: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}})
	if again.Status != "failed" || !strings.Contains(again.Message, "no longer a draft") || s.balance(s.shirt, 12) != 2 {
		t.Fatalf("rewriting a placed order: %+v", again)
	}
}

// Prices that already include tax keep their gross: the tax is taken out of them, not added.
func TestManualOrderWithTaxInclusivePrices(t *testing.T) {
	s := newShop(t)
	s.exec(`UPDATE commerce.store_settings SET prices_include_tax=true WHERE true`)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	if o := s.order(id); o.Total != "20.00" || o.TotalTax != "3.19" || !o.PricesIncludeTax || o.LineItems[0].Total != "16.806723" {
		t.Fatalf("tax-inclusive order: total %s tax %s line %s", o.Total, o.TotalTax, o.LineItems[0].Total)
	}
}

func TestManualSavePublishesConsentedPlacedOrderOnce(t *testing.T) {
	s := newShop(t)
	s.exec(`INSERT INTO public.klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','key',true,now());
		INSERT INTO commerce.customers(id,email,accepts_marketing) VALUES(20,'buyer@example.test',true)`)
	input := ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "pending", CustomerID: 20, Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.ebook, Quantity: 1}}}}
	for range 2 {
		out, err := s.svc.SaveManual(t.Context(), s.actor, input)
		if err != nil || out.Status != "saved" {
			t.Fatalf("manual order %+v: %v", out, err)
		}
	}
	if got := s.count(`SELECT count(*) FROM klaviyo_deliveries WHERE customer_id=20 AND kind='order.created'`); got != 1 {
		t.Fatalf("manual order queued %d times", got)
	}
}

// A manual order records the basis the store shows a cart on, which is what the customer's order page and emails
// read, whichever basis the catalog's prices are entered in.
func TestManualOrderRecordsTheStoresDisplayBasis(t *testing.T) {
	for _, c := range []struct {
		name, sql        string
		shown            bool
		total, tax, line string
	}{
		{"a German store with net prices shows tax in its amounts", ``, true, "23.80", "3.80", "20.00"},
		{"unless the store shows its cart without tax", `UPDATE commerce.store_settings SET checkout_settings='{"taxes":{"display_cart":"excl"}}' WHERE true`, false, "23.80", "3.80", "20.00"},
		{"gross prices shown without tax stay gross", `UPDATE commerce.store_settings SET prices_include_tax=true, checkout_settings='{"taxes":{"display_cart":"excl"}}' WHERE true`, false, "20.00", "3.19", "16.806723"},
		{"a store outside the EU follows how its prices are entered", `UPDATE commerce.store_settings SET base_country='US' WHERE true`, false, "23.80", "3.80", "20.00"},
		{"and shows tax when it is set to", `UPDATE commerce.store_settings SET base_country='US', checkout_settings='{"taxes":{"display_cart":"incl"}}' WHERE true`, true, "23.80", "3.80", "20.00"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShop(t)
			if c.sql != "" {
				s.exec(c.sql)
			}
			id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
			if o := s.order(id); o.PricesIncludeTax != c.shown || o.Total != c.total || o.TotalTax != c.tax || o.LineItems[0].Total != c.line {
				t.Fatalf("shown with tax %t, total %s tax %s line %s", o.PricesIncludeTax, o.Total, o.TotalTax, o.LineItems[0].Total)
			}
		})
	}
}

// The merchant types a shipping charge before tax, as shipping is always entered (shipping.md "Tax"); the order
// taxes it by the store's shipping rates for the address it taxes by, as the checkout does. What the customer
// reads adds up on either display basis: with tax in the rows, or with the tax as its own row.
func TestManualOrderTaxesItsShipping(t *testing.T) {
	for _, c := range []struct {
		name, sql                    string
		line                         ManualShippingLine
		address                      OrderAddress
		shown                        bool
		subtotal, shipping, tax, due int64 // cents: merchandise net, shipping net, all tax, total
		shippingTax                  string
	}{
		// Shirt 20.00 + 19% = 23.80; shipping 4.90 + 19% = 5.83.
		{"a German store showing tax", ``, ManualShippingLine{MethodTitle: "DHL", Amount: "4.90"}, german, true, 2000, 490, 473, 2963, "0.93"},
		{"a German store showing amounts without tax", `UPDATE commerce.store_settings SET checkout_settings='{"taxes":{"display_cart":"excl"}}' WHERE true`,
			ManualShippingLine{MethodTitle: "DHL", Amount: "4.90"}, german, false, 2000, 490, 473, 2963, "0.93"},
		// Gross merchandise prices do not make the shipping price gross.
		{"prices entered with tax", `UPDATE commerce.store_settings SET prices_include_tax=true WHERE true`,
			ManualShippingLine{MethodTitle: "DHL", Amount: "4.90"}, german, true, 1681, 490, 412, 2583, "0.93"},
		{"a tax the caller states is kept", ``, ManualShippingLine{MethodTitle: "DHL", Amount: "4.90", Tax: "0.50"}, german, true, 2000, 490, 430, 2920, "0.50"},
		{"a stated zero exempts the charge", ``, ManualShippingLine{MethodTitle: "DHL", Amount: "4.90", Tax: "0"}, german, true, 2000, 490, 380, 2870, "0.00"},
		{"a free charge has no tax", ``, ManualShippingLine{MethodTitle: "Pickup", Amount: "0"}, german, true, 2000, 0, 380, 2380, "0.00"},
		{"a rate that leaves shipping alone", `UPDATE commerce.tax_rates SET shipping=false WHERE true`,
			ManualShippingLine{MethodTitle: "DHL", Amount: "4.90"}, german, true, 2000, 490, 380, 2870, "0.00"},
		{"an address no rate covers", ``, ManualShippingLine{MethodTitle: "Post", Amount: "4.90"},
			OrderAddress{FirstName: "Ada", LastName: "Lovelace", Address1: "1 Main St", City: "Oslo", Postcode: "0150", Country: "NO", Email: "ada@example.test"}, true, 2000, 490, 0, 2490, "0.00"},
		// The shipping class follows the items unless the store names one.
		{"shipping in the class the store names", `INSERT INTO commerce.tax_rates(country_code,state_code,postcode_pattern,city_pattern,tax_class,name,rate,priority,compound,shipping,position)
			VALUES('DE','','','','reduced-rate','VAT 7',7,1,false,true,1); UPDATE commerce.store_settings SET shipping_tax_class='reduced-rate' WHERE true`,
			ManualShippingLine{MethodTitle: "DHL", Amount: "4.90"}, german, true, 2000, 490, 414, 2904, "0.34"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newShop(t)
			for _, sql := range strings.Split(c.sql, ";") {
				if strings.TrimSpace(sql) != "" {
					s.exec(sql)
				}
			}
			lines := []ManualShippingLine{c.line}
			out, err := s.svc.SaveManual(t.Context(), s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "pending", Billing: c.address, Shipping: c.address,
				LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}, ShippingLines: &lines}})
			if err != nil || out.Status != "saved" {
				t.Fatalf("%+v %v", out, err)
			}
			o := s.order(out.ID)
			// Amounts before tax are kept finer than cents when prices include tax; the customer reads cents.
			cents := func(v string) int64 {
				r, ok := new(big.Rat).SetString(v)
				if !ok {
					t.Fatalf("%q is not an amount", v)
				}
				f, _ := r.Mul(r, big.NewRat(100, 1)).Float64()
				return int64(math.Round(f))
			}
			subtotal, shipping, tax, total := cents(o.Subtotal), cents(o.ShippingTotal), cents(o.TotalTax), cents(o.Total)
			if subtotal != c.subtotal || shipping != c.shipping || tax != c.tax || total != c.due || o.PricesIncludeTax != c.shown ||
				len(o.ShippingLines) != 1 || cents(o.ShippingLines[0].Total) != c.shipping || o.ShippingLines[0].TotalTax != c.shippingTax {
				t.Fatalf("subtotal %s shipping %s tax %s total %s shown with tax %t, lines %+v", o.Subtotal, o.ShippingTotal, o.TotalTax, o.Total, o.PricesIncludeTax, o.ShippingLines)
			}
			// Conservation: the amounts before tax and the tax are the total, and so are the rows the customer
			// reads, whose merchandise and shipping carry their own tax when the store shows tax.
			lineTax, shippingTax := cents(o.LineItems[0].TotalTax), cents(o.ShippingLines[0].TotalTax)
			if subtotal+shipping+tax != total || lineTax+shippingTax != tax {
				t.Fatalf("net %d + %d and tax %d (items %d, shipping %d) against total %d", subtotal, shipping, tax, lineTax, shippingTax, total)
			}
			rows := subtotal + shipping + tax
			if o.PricesIncludeTax {
				rows = (subtotal + lineTax) + (shipping + shippingTax)
			}
			if rows != total {
				t.Fatalf("the customer's rows come to %d, the total is %d", rows, total)
			}
			// The order keeps the tax by rate, as a checkout order does: a refund returns it rate by rate.
			want := 0
			if shippingTax > 0 && c.line.Tax == "" {
				want = 1
			}
			if n := s.count(`SELECT count(*) FROM commerce.order_shipping_lines l, jsonb_each_text(l.taxes_by_rate) r WHERE l.order_id=$1 AND r.value::numeric=l.tax`, out.ID); n != want {
				t.Fatalf("shipping tax by rate: %d rows, want %d", n, want)
			}
		})
	}
}

// A draft keeps the shipping it was saved with when a later save leaves the list out, and a list sent again
// without a tax is taxed for the address the order then has. A save that leaves the list out but moves the
// order to another tax address taxes the kept charges there, a stated tax included; at the same address a
// stated tax stays.
func TestManualDraftShippingTaxFollowsTheAddress(t *testing.T) {
	s := newShop(t)
	save := func(in ManualInput) int64 {
		t.Helper()
		in.Key = uuid.NewString()
		out, err := s.svc.SaveManual(t.Context(), s.actor, in)
		if err != nil || out.Status != "saved" {
			t.Fatalf("%+v %v", out, err)
		}
		return out.ID
	}
	lines := []ManualShippingLine{{MethodTitle: "DHL", Amount: "4.90"}}
	items := []ManualLine{{ProductID: s.shirt, Quantity: 1}}
	id := save(ManualInput{Order: ManualOrder{Status: "checkout-draft", Billing: german, Shipping: german, LineItems: items, ShippingLines: &lines}})
	draft, err := s.svc.ManualDraft(t.Context(), s.actor.StoreID, id)
	if err != nil || draft.Order.ShippingLines == nil || len(*draft.Order.ShippingLines) != 1 || (*draft.Order.ShippingLines)[0].Tax != "0.93" {
		t.Fatalf("draft: %+v %v", draft.Order.ShippingLines, err)
	}
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "checkout-draft", Billing: german, Shipping: german, LineItems: items}})
	if o := s.order(id); o.ShippingLines[0].TotalTax != "0.93" || o.Total != "29.63" {
		t.Fatalf("kept shipping: %+v total %s", o.ShippingLines, o.Total)
	}
	norway := german
	norway.Country, norway.City, norway.Postcode = "NO", "Oslo", "0150"
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "checkout-draft", Billing: norway, Shipping: norway, LineItems: items, ShippingLines: &lines}})
	if o := s.order(id); o.ShippingLines[0].TotalTax != "0.00" || o.Total != "24.90" {
		t.Fatalf("shipping to Norway: %+v total %s", o.ShippingLines, o.Total)
	}

	// The list left out: the kept charge follows the address, and keeps its tax by rate.
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "checkout-draft", Billing: german, Shipping: german, LineItems: items}})
	if o := s.order(id); len(o.ShippingLines) != 1 || o.ShippingLines[0].MethodTitle != "DHL" || o.ShippingLines[0].TotalTax != "0.93" || o.Total != "29.63" {
		t.Fatalf("kept shipping back in Germany: %+v total %s", o.ShippingLines, o.Total)
	}
	if n := s.count(`SELECT count(*) FROM commerce.order_shipping_lines l, jsonb_each_text(l.taxes_by_rate) r WHERE l.order_id=$1 AND r.value::numeric=l.tax`, id); n != 1 {
		t.Fatalf("shipping tax by rate after the move: %d rows", n)
	}
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "checkout-draft", Billing: norway, Shipping: norway, LineItems: items}})
	if o := s.order(id); o.ShippingLines[0].TotalTax != "0.00" || o.Total != "24.90" {
		t.Fatalf("kept shipping to Norway: %+v total %s", o.ShippingLines, o.Total)
	}
	// Only the address the store taxes by counts: another billing address while the order ships to Norway
	// leaves the charge as it is.
	elsewhere := german
	elsewhere.City, elsewhere.Postcode = "Hamburg", "20095"
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "checkout-draft", Billing: elsewhere, Shipping: norway, LineItems: items}})
	if o := s.order(id); o.ShippingLines[0].TotalTax != "0.00" {
		t.Fatalf("billing moved, shipping did not: %+v", o.ShippingLines)
	}

	// A tax the caller stated stays while the address does, and gives way when the order moves.
	stated := []ManualShippingLine{{MethodTitle: "DHL", Amount: "4.90", Tax: "0.50"}}
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "checkout-draft", Billing: german, Shipping: german, LineItems: items, ShippingLines: &stated}})
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "checkout-draft", Billing: german, Shipping: german, LineItems: items, CustomerNote: "Leave at the door"}})
	if o := s.order(id); o.ShippingLines[0].TotalTax != "0.50" {
		t.Fatalf("stated tax at the same address: %+v", o.ShippingLines)
	}
	save(ManualInput{ID: id, ExpectedVersion: s.version(id), Order: ManualOrder{Status: "pending", Billing: norway, Shipping: norway, LineItems: items}})
	if o := s.order(id); o.ShippingLines[0].TotalTax != "0.00" || o.Total != "24.90" {
		t.Fatalf("stated tax after the move: %+v total %s", o.ShippingLines, o.Total)
	}
}

// The shipping dialog asks what a charge will carry before the order is saved.
func TestManualShippingTaxQuote(t *testing.T) {
	s := newShop(t)
	quote := func(q ManualShippingQuote) ManualShippingTax {
		t.Helper()
		out, err := s.svc.QuoteManualShipping(t.Context(), s.actor.StoreID, q)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := quote(ManualShippingQuote{Amount: "4.90", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}})
	if got.Tax != "0.93" || got.Total != "5.83" || got.Currency != "EUR" || len(got.Rates) != 1 || got.Rates[0].Name != "VAT" || got.Rates[0].Rate != "19" || got.Rates[0].Tax != "0.93" {
		t.Fatalf("%+v", got)
	}
	// Before any product or address: the store's own address and the standard class.
	if got := quote(ManualShippingQuote{Amount: "10"}); got.Tax != "1.90" || got.Total != "11.90" {
		t.Fatalf("empty order: %+v", got)
	}
	norway := german
	norway.Country = "NO"
	if got := quote(ManualShippingQuote{Amount: "4.90", Billing: norway, Shipping: norway}); got.Tax != "0.00" || got.Total != "4.90" || len(got.Rates) != 0 {
		t.Fatalf("Norway: %+v", got)
	}
	if _, err := s.svc.QuoteManualShipping(t.Context(), s.actor.StoreID, ManualShippingQuote{Amount: "4.905"}); !errors.Is(err, ErrManualInvalid) {
		t.Fatalf("an amount finer than cents: %v", err)
	}
}

func TestMarkPaidFinalizesGuestDraftOnce(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	before := s.balance(s.shirt, 12)
	out, err := s.svc.SaveManual(ctx, s.actor, ManualInput{Key: uuid.NewString(), Order: ManualOrder{Status: "checkout-draft", LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}})
	if err != nil || out.Status != "saved" {
		t.Fatalf("guest draft: %+v %v", out, err)
	}
	ops, err := s.svc.Operations(ctx, s.actor.StoreID, out.ID)
	if err != nil || !ops.CanMarkPaid || ops.CanCancel || ops.CanRefund {
		t.Fatalf("draft actions: %+v %v", ops, err)
	}
	in := OperationInput{Key: uuid.NewString(), ExpectedVersion: ops.Version}
	for range 2 {
		paid, err := s.svc.Operate(ctx, s.actor, out.ID, "mark-paid", "", in)
		if err != nil || paid.Status != "saved" || s.order(out.ID).Status != "processing" || s.balance(s.shirt, 12) != before-1 {
			t.Fatalf("pay: %+v %v", paid, err)
		}
	}
	ops, err = s.svc.Operations(ctx, s.actor.StoreID, out.ID)
	if err != nil || ops.CanMarkPaid || !ops.CanCancel || !ops.CanRefund || ops.Lines[0].Returnable != 0 {
		t.Fatalf("paid actions: %+v %v", ops, err)
	}
}

func TestBusinessDraftApproval(t *testing.T) {
	s := newShop(t)
	s.exec(`INSERT INTO commerce.customers(id,email) VALUES(20,'buyer@example.test'),(21,'other@example.test');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES (88,NULL,'Acme','{}'),(89,88,'HQ','{"buyers":{"20":"ordering"},"terms":30,"review":true,"flexible":true,"address":{}}')`)
	in := ManualInput{Key: uuid.NewString(), Order: ManualOrder{CustomerID: 21, LocationID: "89", PO: "PO-42", Status: "checkout-draft", Billing: german, Shipping: german, LineItems: []ManualLine{{ProductID: s.shirt, Quantity: 1}}}}
	if out, err := s.svc.SaveManual(t.Context(), s.actor, in); err == nil && out.Status == "saved" {
		t.Fatal("unassigned buyer authorized")
	}
	in.Key = uuid.NewString()
	in.Order.CustomerID = 20
	saved, err := s.svc.SaveManual(t.Context(), s.actor, in)
	if err != nil || saved.Status != "saved" {
		t.Fatal(saved, err)
	}
	draft, err := s.svc.ManualDraft(t.Context(), s.actor.StoreID, saved.ID)
	if err != nil || draft.Order.LocationID != "89" || draft.Order.PO != "PO-42" {
		t.Fatal(draft, err)
	}
	draft.Order.Status = "pending"
	in = ManualInput{ID: saved.ID, Key: uuid.NewString(), ExpectedVersion: draft.Version, Order: draft.Order}
	out, err := s.svc.SaveManual(t.Context(), s.actor, in)
	if err != nil || out.Status != "saved" {
		t.Fatal(out, err)
	}
	result := s.order(out.ID)
	if result.ManualDraft || result.Business == nil || result.Business.Terms != 30 || result.Business.Company != "Acme" || result.Business.PO != "PO-42" {
		t.Fatal("missing business terms")
	}
}
