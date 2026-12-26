package analytics

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/platform/pgtest"
)

// nativeOrder is an order as Storefront's InsertOrder writes it: decimal amounts in the order's currency,
// shipping and discount without tax, tax_total with the shipping tax, total_amount with everything.
type nativeOrder struct {
	store                              uuid.UUID
	id                                 int64
	state, funds, method               string
	currency, rate, email              string
	subtotal, discount, shipping, tax  string
	shippingTax, total, refunded, made string
}

func insertNativeOrder(t *testing.T, db *pgxpool.Pool, o nativeOrder) {
	t.Helper()
	if o.currency == "" {
		o.currency, o.rate = "USD", "1"
	}
	if o.method == "" {
		o.method = "cod"
	}
	for _, v := range []*string{&o.discount, &o.shipping, &o.tax, &o.shippingTax, &o.refunded} {
		if *v == "" {
			*v = "0"
		}
	}
	if o.subtotal == "" {
		o.subtotal = o.total
	}
	_, err := db.Exec(t.Context(), `INSERT INTO commerce.orders( id, number, order_key, checkout_id, source, order_state, funds_state, stock_state,
    fulfillment_holds, market_id, locale, currency, price_decimals, exchange_rate, prices_include_tax, payment_method, payment_method_title,
    provider_reference, billing_address, shipping_address, subtotal_amount, discount_total, discount_tax, shipping_total,
    shipping_tax, tax_total, total_amount, refunded_total, location_needed, customer_note, created_at)
 VALUES ( $1, $1::bigint::text, 'key-' || $1::bigint::text, gen_random_uuid(), 'storefront', $2, $3, 'reduced',
    '{}', 'us', 'en_US', $4, 2, $5, false, $6, $6,
    '', jsonb_build_object('email', $7::text), '{}', $8::numeric, $9::numeric, 0, $10::numeric,
    $11::numeric, $12::numeric, $13::numeric, $14::numeric, false, '', $15::timestamptz)`, o.id, o.state, o.funds, o.currency, o.rate, o.method, o.email, o.subtotal, o.discount, o.shipping,
		o.shippingTax, o.tax, o.total, o.refunded, o.made)
	if err != nil {
		t.Fatal(err)
	}
}

// nativeLine is an order line as InsertOrderLines writes it; refunds later raise the refunded_* columns.
type nativeLine struct {
	store                    uuid.UUID
	order, product, variant  int64
	title, variantTitle      string
	quantity, refundedQty    int
	net, tax                 string
	refundedNet, refundedTax string
}

func insertNativeLine(t *testing.T, db *pgxpool.Pool, l nativeLine) {
	t.Helper()
	for _, v := range []*string{&l.tax, &l.refundedNet, &l.refundedTax} {
		if *v == "" {
			*v = "0"
		}
	}
	_, err := db.Exec(t.Context(), `INSERT INTO commerce.order_lines( order_id, product_id, variant_id, title, variant_title, sku, image_url, quantity, virtual,
    backorders, unit_price, subtotal_net, total_net, subtotal_tax, total_tax, taxes_by_rate, refunded_qty, refunded_net, refunded_tax, deducted_qty)
 VALUES ( $1, $2, NULLIF($3::bigint, 0), $4, $5, '', '', $6, false, 'no', 0, $7::numeric, $7::numeric, $8::numeric, $8::numeric, '[]', $9, $10::numeric, $11::numeric, $6)`, l.order, l.product, l.variant, l.title, l.variantTitle, l.quantity, l.net, l.tax, l.refundedQty, l.refundedNet, l.refundedTax)
	if err != nil {
		t.Fatal(err)
	}
}

func shopSettings(t *testing.T, db *pgxpool.Pool, store uuid.UUID, zone string) {
	t.Helper()
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.store_settings( currency, price_decimals, low_stock_threshold, checkout_settings)
 VALUES ( 'USD', 2, 3, jsonb_build_object('general', jsonb_build_object('timezone', $1::text)))`, zone); err != nil {
		t.Fatal(err)
	}
}

func at(t *testing.T, value string) func() time.Time {
	t.Helper()
	now, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return func() time.Time { return now }
}

func n(v int64) *int64 { return &v }

func dump(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// A store that never had a Woo connection reports its own orders. New York is five hours behind UTC in
// January, so 04:30Z and 05:30Z of the same UTC date are two different shop days.
func TestAnalyticsReadsNativeOrders(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	peer := pgtest.IsolatedPool(t)
	store, other := pgtest.Store(t, db), pgtest.Store(t, peer)
	shopSettings(t, db, store, "America/New_York")

	for _, o := range []nativeOrder{
		// 23:30 on the 10th in the shop: discounted goods 90.00 + tax 9.00 + shipping 5.00 + shipping tax 0.50.
		{store: store, id: 1, state: "processing", funds: "captured", method: "stripe", email: "Ann@Example.test ", subtotal: "100", discount: "10", shipping: "5", shippingTax: "0.5", tax: "9.5", total: "104.5", made: "2026-01-11T04:30:00Z"},
		// 00:30 on the 11th: 11.00 of 44.00 refunded, 1.00 of it tax.
		{store: store, id: 2, state: "completed", funds: "partially_refunded", method: "stripe", email: "bob@example.test", tax: "4", subtotal: "40", total: "44", refunded: "11", made: "2026-01-11T05:30:00Z"},
		// Never sales: cancelled, awaiting a bank transfer, unpaid, failed.
		{store: store, id: 3, state: "cancelled", funds: "unpaid", email: "cy@example.test", total: "500", made: "2026-01-10T15:00:00Z"},
		{store: store, id: 4, state: "on-hold", funds: "unpaid", method: "bacs", email: "di@example.test", total: "300", made: "2026-01-11T15:00:00Z"},
		{store: store, id: 5, state: "pending", funds: "unpaid", email: "ed@example.test", total: "200", made: "2026-01-11T16:00:00Z"},
		{store: store, id: 6, state: "failed", funds: "unpaid", email: "flo@example.test", total: "100", made: "2026-01-11T17:00:00Z"},
		// Paid through the test gateway: counted beside the figures, in none of them.
		{store: store, id: 7, state: "processing", funds: "paid", method: "merqa_test", email: "gus@example.test", total: "77", made: "2026-01-11T18:00:00Z"},
		// The previous period: Ann's first order, which makes her a returning customer on the 10th.
		{store: store, id: 8, state: "processing", funds: "unpaid", email: "ann@example.test", total: "20", made: "2026-01-09T15:00:00Z"},
		// Another market's currency, 0.8 EUR per USD: 8.01 EUR is 10.0125 USD. No email and no account.
		{store: store, id: 9, state: "completed", funds: "captured", method: "stripe", currency: "EUR", rate: "0.8", total: "8.01", made: "2026-01-11T18:00:00Z"},
		// Just outside the four days: 00:30 on the 12th and 23:59 on the 7th.
		{store: store, id: 10, state: "processing", funds: "captured", email: "hal@example.test", total: "1", made: "2026-01-12T05:30:00Z"},
		{store: store, id: 11, state: "processing", funds: "captured", email: "ivy@example.test", total: "2", made: "2026-01-08T04:59:00Z"},
		// Another store's order on the same shop day, from the same email.
		{store: other, id: 1, state: "processing", funds: "captured", email: "ann@example.test", total: "9999", made: "2026-01-10T15:00:00Z"},
	} {
		insertNativeOrder(t, map[uuid.UUID]*pgxpool.Pool{store: db, other: peer}[o.store], o)
	}
	for _, l := range []nativeLine{
		{store: store, order: 1, product: 11, title: "Mug", quantity: 2, net: "60", tax: "6"},
		{store: store, order: 1, product: 12, variant: 121, title: "Shirt", variantTitle: "Blue", quantity: 1, net: "30", tax: "3"},
		{store: store, order: 2, product: 11, title: "Mug", quantity: 2, net: "40", tax: "4", refundedQty: 1, refundedNet: "10", refundedTax: "1"},
		{store: store, order: 3, product: 11, title: "Mug", quantity: 20, net: "500"},
		{store: store, order: 7, product: 11, title: "Mug", quantity: 3, net: "77"},
		{store: store, order: 8, product: 11, title: "Mug", quantity: 1, net: "20"},
		{store: store, order: 9, product: 13, title: "Cap", quantity: 1, net: "8.01"},
		{store: other, order: 1, product: 11, title: "Mug", quantity: 50, net: "9999"},
	} {
		insertNativeLine(t, map[uuid.UUID]*pgxpool.Pool{store: db, other: peer}[l.store], l)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.order_refunds( order_id, ledger_refund_id, kind, provider_reference, amount, tax_amount, lines)
 VALUES ( 2, gen_random_uuid(), 'online', 're_1', 11, 1, '{}')`); err != nil {
		t.Fatal(err)
	}

	svc := New(Deps{DB: db, Now: at(t, "2026-01-20T12:00:00Z")})
	got, err := svc.CommerceReport(ctx, store, ReportInput{Start: "2026-01-10", End: "2026-01-11"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Currency != "USD" || got.Decimals != 2 || got.Timezone != "America/New_York" || got.Today != "2026-01-20" || got.GeneratedAt != "2026-01-20T12:00:00Z" {
		t.Fatalf("shop facts: %+v", got)
	}

	// Order 1: sales 104.50 = gross 100.00 - discounts 10.00 + shipping 5.00 + taxes 9.50.
	// Order 2: sales 44.00 - 11.00 = 33.00 = gross 40.00 - returns 10.00 + taxes (4.00 - 1.00).
	// Order 9: 8.01 / 0.8 = 10.0125, rounded once to 10.01.
	parts := func(gross, discounts, returns, shipping, taxes int64) CommerceParts {
		return CommerceParts{GrossSales: n(gross), Discounts: n(discounts), Returns: n(returns), Shipping: n(shipping), Taxes: n(taxes)}
	}
	unknown := func(orders, sales int64) *AttributionReport {
		return &AttributionReport{Model: "last_non_direct", WindowDays: 30, UnknownOrders: orders,
			Channels:  []AttributionRow{{Key: "unknown", Orders: orders, Sales: sales}},
			Sources:   []AttributionRow{{Key: "(unknown)", Orders: orders, Sales: sales}},
			Campaigns: []AttributionRow{{Key: "(unknown)", Orders: orders, Sales: sales}}}
	}
	current := CommercePeriod{Start: "2026-01-10", End: "2026-01-11", TestOrders: n(1),
		Totals: CommerceTotals{Sales: 14751, SalesBeforeRefunds: 15851, Refunds: 1100, Orders: 3, AverageOrderValue: n(4917), CommerceParts: parts(15001, 1000, 1000, 500, 1250)},
		Daily: []CommerceDay{
			{Date: "2026-01-10", Sales: 10450, Orders: 1, CommerceParts: parts(10000, 1000, 0, 500, 950)},
			{Date: "2026-01-11", Sales: 4301, Orders: 2, CommerceParts: parts(5001, 0, 1000, 0, 300)},
		},
		// Ann ordered before the period, Bob's first order is in it, the EUR order names nobody.
		Customers:   CommerceCustomers{New: 1, Returning: 1, UnknownOrders: 1},
		Attribution: unknown(3, 14751)}
	previous := CommercePeriod{Start: "2026-01-08", End: "2026-01-09", TestOrders: n(0),
		Totals: CommerceTotals{Sales: 2000, SalesBeforeRefunds: 2000, Orders: 1, AverageOrderValue: n(2000), CommerceParts: parts(2000, 0, 0, 0, 0)},
		Daily: []CommerceDay{
			{Date: "2026-01-08", CommerceParts: parts(0, 0, 0, 0, 0)},
			{Date: "2026-01-09", Sales: 2000, Orders: 1, CommerceParts: parts(2000, 0, 0, 0, 0)},
		},
		Customers:   CommerceCustomers{New: 1},
		Attribution: unknown(1, 2000)}
	if !reflect.DeepEqual(got.Current, current) {
		t.Errorf("current period\n got %s\nwant %s", dump(got.Current), dump(current))
	}
	if !reflect.DeepEqual(got.Previous, previous) {
		t.Errorf("previous period\n got %s\nwant %s", dump(got.Previous), dump(previous))
	}
	adds := func(c CommerceParts, sales int64) bool {
		return *c.GrossSales-*c.Discounts-*c.Returns+*c.Shipping+*c.Taxes == sales
	}
	for _, p := range []CommercePeriod{got.Current, got.Previous} {
		if !adds(p.Totals.CommerceParts, p.Totals.Sales) {
			t.Errorf("the breakdown of %s..%s does not add up to its sales", p.Start, p.End)
		}
		for _, d := range p.Daily {
			if !adds(d.CommerceParts, d.Sales) {
				t.Errorf("the breakdown of %s does not add up to its sales", d.Date)
			}
		}
	}

	// Only the period's own sales, with tax and less the refunded part of a line: Mug 66.00 + (44.00 - 11.00).
	products := []CommerceProduct{
		{ProductID: 11, Name: "Mug", Quantity: 3, Sales: 9900},
		{ProductID: 12, VariationID: 121, Name: "Shirt - Blue", Quantity: 1, Sales: 3300},
		{ProductID: 13, Name: "Cap", Quantity: 1, Sales: 1001},
	}
	if got.ProductSalesTotal != 14201 {
		t.Errorf("line sales with tax and allocated refunds = %d", got.ProductSalesTotal)
	}
	if !reflect.DeepEqual(got.Products, products) {
		t.Errorf("top products\n got %+v\nwant %+v", got.Products, products)
	}
	if len(got.LowStock) != 0 || got.LowStockTotal != 0 || got.Current.Sessions != nil || got.SessionsSince != nil {
		t.Errorf("a store without products or visits: %+v", got)
	}

	// The other store, which never saved settings, reports its own order in UTC days and nothing else.
	foreign, err := New(Deps{DB: peer, Now: at(t, "2026-01-20T12:00:00Z")}).CommerceReport(ctx, other, ReportInput{Start: "2026-01-10", End: "2026-01-11"})
	if err != nil {
		t.Fatal(err)
	}
	if foreign.Timezone != "UTC" || foreign.Current.Totals.Orders != 1 || foreign.Current.Totals.Sales != 999900 || foreign.Previous.Totals.Orders != 0 ||
		foreign.Current.Customers != (CommerceCustomers{New: 1}) || len(foreign.Products) != 1 || foreign.Products[0].Quantity != 50 {
		t.Errorf("other store: %s", dump(foreign))
	}
}

// A one-day report carries the day's clock hours. Berlin's clocks go forward on 2026-03-29, so that day
// has no hour 2; the shop's current day stops at now. Low stock is the catalog as it is now.
func TestAnalyticsReportsHoursAndLowStock(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	peer := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "Europe/Berlin")
	for _, o := range []nativeOrder{
		{store: store, id: 1, state: "processing", funds: "captured", email: "a@example.test", total: "10", made: "2026-03-28T22:30:00Z"}, // 23:30 the day before
		{store: store, id: 2, state: "processing", funds: "captured", email: "b@example.test", total: "20", made: "2026-03-29T00:30:00Z"}, // 01:30
		{store: store, id: 3, state: "processing", funds: "captured", email: "c@example.test", total: "30", made: "2026-03-29T01:30:00Z"}, // 03:30, an hour later
		{store: store, id: 4, state: "processing", funds: "captured", email: "d@example.test", total: "40", made: "2026-03-29T01:45:00Z"}, // 03:45
	} {
		insertNativeOrder(t, db, o)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The shop's threshold is 3. A product that counts its stock and has no balance yet holds 0.
	exec(`INSERT INTO commerce.products( id, title, slug, status, product_kind, manage_stock, low_stock_threshold) VALUES
 ( 21, 'Lamp', 'lamp', 'active', 'simple', true, NULL), ( 22, 'Desk', 'desk', 'active', 'simple', true, 10), ( 23, 'Chair', 'chair', 'active', 'simple', true, NULL), ( 24, 'Unlisted', 'unlisted', 'draft', 'simple', true, NULL), ( 25, 'Poster', 'poster', 'active', 'simple', false, NULL), ( 26, 'Tee', 'tee', 'active', 'variable', false, NULL), ( 27, 'Rug', 'rug', 'active', 'simple', true, NULL)`)
	exec(`INSERT INTO commerce.product_variants( id, product_id, title, manage_stock, status) VALUES
 ( 261, 26, 'Red', true, 'publish'), ( 262, 26, 'Green', true, 'private'), ( 263, 26, 'Blue', false, 'publish')`)
	if _, err := peer.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,status,product_kind,manage_stock) VALUES(21,'Foreign','foreign','active','simple',true)`); err != nil {
		t.Fatal(err)
	}
	for _, pool := range []*pgxpool.Pool{db, peer} {
		if _, err := pool.Exec(ctx, `INSERT INTO commerce.stock_locations(location_id,rank) VALUES(0,0),(5,1)`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO commerce.stock_owners(owner_id) SELECT id FROM commerce.products WHERE id BETWEEN 21 AND 25`); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.stock_balances( owner_id, location_id, quantity) VALUES
 ( 21, 0, 1), ( 21, 5, 1), ( 22, 0, 10), ( 23, 5, 4), ( 24, 0, 0), ( 25, 0, 0)`)
	if _, err := peer.Exec(ctx, `INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(21,0,0)`); err != nil {
		t.Fatal(err)
	}

	svc := New(Deps{DB: db, Now: at(t, "2026-03-29T13:20:00Z")}) // 15:20 in Berlin
	got, err := svc.CommerceReport(ctx, store, ReportInput{Today: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Today != "2026-03-29" || got.Current.Start != "2026-03-29" || got.Current.End != "2026-03-29" || got.Previous.Start != "2026-03-28" || got.Previous.End != "2026-03-28" ||
		got.Current.Totals.Sales != 9000 || got.Current.Totals.Orders != 3 || got.Previous.Totals.Sales != 1000 || len(got.Current.Hourly) != 24 || len(got.Previous.Hourly) != 24 {
		t.Fatalf("today: %s", dump(got))
	}
	for h, hour := range got.Current.Hourly {
		want := map[int]int64{1: 2000, 3: 7000}[h]
		switch known := h <= 15 && h != 2; {
		case hour.Hour != h || (hour.Sales != nil) != known || (hour.Orders != nil) != known || (hour.GrossSales != nil) != known:
			t.Errorf("hour %d of today: %s", h, dump(hour))
		case known && (*hour.Sales != want || *hour.GrossSales != want || (*hour.Orders > 0) != (want > 0)):
			t.Errorf("hour %d of today: %s, want sales %d", h, dump(hour), want)
		}
	}
	for h, hour := range got.Previous.Hourly {
		want := map[int]int64{23: 1000}[h]
		if hour.Sales == nil || *hour.Sales != want {
			t.Errorf("hour %d of the day before: %s, want sales %d", h, dump(hour), want)
		}
	}
	stock := []CommerceStock{
		{ProductID: 27, Name: "Rug", Quantity: 0, Threshold: 3},
		{ProductID: 261, ParentID: 26, Name: "Tee - Red", Quantity: 0, Threshold: 3},
		{ProductID: 21, Name: "Lamp", Quantity: 2, Threshold: 3},
		{ProductID: 22, Name: "Desk", Quantity: 10, Threshold: 10},
	}
	if !reflect.DeepEqual(got.LowStock, stock) || got.LowStockTotal != 4 {
		t.Errorf("low stock\n got %+v (%d)\nwant %+v", got.LowStock, got.LowStockTotal, stock)
	}

	// Without dates: the last 30 shop days up to today, and the 30 before them.
	got, err = svc.CommerceReport(ctx, store, ReportInput{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Current.Start != "2026-02-28" || got.Current.End != "2026-03-29" || got.Previous.Start != "2026-01-29" || got.Previous.End != "2026-02-27" ||
		len(got.Current.Daily) != 30 || len(got.Previous.Daily) != 30 || got.Current.Hourly != nil || got.Current.Totals.Sales != 10000 || got.Current.Daily[28].Sales != 1000 || got.Current.Daily[29].Sales != 9000 {
		t.Errorf("default range: %s", dump(got))
	}
	// A day the shop has not reached yet is not a report.
	if _, err := svc.CommerceReport(ctx, store, ReportInput{Start: "2026-03-29", End: "2026-03-30"}); !errors.Is(err, ErrReportRange) {
		t.Errorf("a future day: %v", err)
	}
}

// Unlike currencies are never added: an order in another currency without a recorded rate fails the
// report. A test-gateway order is in no figure, so its currency does not matter.
func TestAnalyticsRefusesAnOrderWithoutARate(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	svc := New(Deps{DB: db, Now: at(t, "2026-01-20T12:00:00Z")})
	in := ReportInput{Start: "2026-01-10", End: "2026-01-10"}

	insertNativeOrder(t, db, nativeOrder{store: store, id: 1, state: "processing", funds: "paid", method: "merqa_test", currency: "GBP", email: "a@example.test", total: "5", made: "2026-01-10T10:00:00Z"})
	got, err := svc.CommerceReport(ctx, store, in)
	if err != nil || got.Current.Totals.Orders != 0 || *got.Current.TestOrders != 1 {
		t.Fatalf("test order only: %s, %v", dump(got), err)
	}
	for _, rate := range []string{"", "0", "abc", "-2"} {
		insertNativeOrder(t, db, nativeOrder{store: store, id: 2, state: "processing", funds: "captured", currency: "GBP", rate: rate, email: "b@example.test", total: "5", made: "2026-01-10T11:00:00Z"})
		var refusal *adminerr.Error
		if _, err := svc.CommerceReport(ctx, store, in); !errors.As(err, &refusal) || refusal.Status != 422 || refusal.Code != "merqa_report_currency" {
			t.Errorf("rate %q: %v", rate, err)
		}
		if _, err := db.Exec(ctx, `DELETE FROM commerce.orders WHERE id = 2`); err != nil {
			t.Fatal(err)
		}
	}
}
