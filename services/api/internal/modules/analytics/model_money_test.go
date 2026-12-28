package analytics

import (
	"slices"
	"testing"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/platform/pgtest"
)

func TestFrozenShopCurrency(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "UTC")
	_, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount,created_at) VALUES
 (1,'completed','USD',2,'USD',2,'1',20,'2026-01-10T12:00:00Z'),
 (2,'completed','GBP',3,NULL,NULL,NULL,12.345,'2026-01-10T12:00:00Z'),
 (3,'completed','EUR',2,'EUR',2,'1',7,'2026-01-10T12:00:00Z');
 UPDATE commerce.store_settings SET currency='EUR'`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Deps{DB: db, Now: at(t, "2026-01-20T12:00:00Z")}).CommerceReport(ctx, store, ReportInput{Start: "2026-01-10", End: "2026-01-10"})
	if err != nil || r.Current.Totals.Sales != 700 || r.Current.Totals.Orders != 3 || len(r.Current.CurrencyGroups) != 2 ||
		r.Current.Totals.AverageOrderValue == nil || *r.Current.Totals.AverageOrderValue != 700 ||
		r.Current.Daily[0].Orders != 3 || *r.Current.Hourly[12].Orders != 3 || r.Current.Attribution.UnknownOrders != 3 {
		t.Fatalf("%s %v", dump(r.Current), err)
	}
	for _, g := range r.Current.CurrencyGroups {
		if g.Orders != 1 || !(g.Currency == "GBP" && g.Unknown && g.Sales == 12345 || g.Currency == "USD" && !g.Unknown && g.Sales == 2000) {
			t.Fatalf("%+v", g)
		}
	}
}

func TestRefundedLineNetSales(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "UTC")
	_, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount,tax_total,refunded_total,created_at) VALUES
 (1,'processing','USD',2,'USD',2,'1',31,1,11,'2026-01-10T12:00:00Z');
 INSERT INTO commerce.order_lines(order_id,id,product_id,quantity,total_net,total_tax) VALUES(1,1,1,1,10,1),(1,2,2,1,20,0);
 INSERT INTO commerce.order_refunds(order_id,id,ledger_refund_id,amount,tax_amount,created_at) VALUES(1,1,gen_random_uuid(),11,1,'2026-01-12');
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,1,1,1,10,1)`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Deps{DB: db, Now: at(t, "2026-01-20T12:00:00Z")}).CommerceReport(ctx, store, ReportInput{Start: "2026-01-10", End: "2026-01-10"})
	if err != nil || r.Current.Totals.Sales != 2000 || *r.Current.Totals.Taxes != 0 || r.ProductSalesTotal != 2000 || len(r.Products) == 0 || r.Products[0].ProductID != 2 {
		t.Fatalf("%s %v", dump(r), err)
	}
}

func TestManualRefundTaxInOrderFacts(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "UTC")
	_, err := db.Exec(ctx, `
 UPDATE commerce.store_settings SET currency='EUR';
 INSERT INTO commerce.orders(id,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount,tax_total,refunded_total,created_at)
 VALUES(1,'processing','EUR',2,'EUR',2,'1',47.60,7.60,23.80,'2026-01-10T12:00:00Z');
 INSERT INTO commerce.order_lines(id,order_id,product_id,quantity,total_net,total_tax,taxes_by_rate)
 VALUES(8,1,1,2,40,7.60,'[{"rate_id":9,"total":"7.60"}]');
 INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind,created_at)
 VALUES(11,1,23.80,3.80,'manual','2026-01-11T12:00:00Z');
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,taxes_by_rate)
 VALUES(1,11,8,1,20,3.80,'{"9":3.80}')`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Deps{DB: db, Now: at(t, "2026-01-20T12:00:00Z")}).CommerceReport(ctx, store, ReportInput{Start: "2026-01-10", End: "2026-01-10"})
	if err != nil {
		t.Fatal(err)
	}
	got := r.Current.Totals
	if got.Refunds != 2380 || got.Taxes == nil || *got.Taxes != 380 || got.Returns == nil || *got.Returns != 2000 {
		t.Fatalf("partial refund: %s", dump(got))
	}
}

func TestRefundsByPostingDate(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "America/New_York")
	// The report spans Oct 31 and Nov 1. The latter has two 01:30s.
	// Order 1 already has a half-cent refund before either period opens.
	_, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount,refunded_total,created_at) VALUES
 (1,'completed','CAD',2,'USD',2,'2',10,0.05,'2026-10-01T12:00Z'),
 (2,'completed','USD',3,'USD',3,'1',10,1.234,'2026-10-01T12:00Z'),
 (3,'completed','USD',2,NULL,NULL,NULL,10,2,'2026-10-01T12:00Z'),
 (4,'cancelled','JPY',0,'JPY',0,'1',500,500,'2026-10-01T12:00Z'),
 (5,'completed','USD',2,'USD',2,'1',10,3,'2026-10-01T12:00Z');
 INSERT INTO commerce.order_refunds(order_id,amount,created_at) VALUES
 (1,0.01,'2026-10-31T03:59:59Z'), (1,0.01,'2026-11-01T03:59:59Z'), (1,0.03,'2026-11-01T04:00Z'),
 (2,1.234,'2026-11-01T05:30Z'), (3,2,'2026-11-01T06:30Z'),
 (4,200,'2026-11-01T05:30Z'), (4,300,'2026-11-01T06:30Z'),
 (5,1,'2026-11-02T04:59:59Z'), (5,2,'2026-11-02T05:00Z');
 UPDATE commerce.store_settings SET currency='EUR'`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Deps{DB: db, Now: at(t, "2026-11-04T12:00:00Z")}).CommerceReport(ctx, store, ReportInput{Start: "2026-11-01", End: "2026-11-01"})
	if err != nil {
		t.Fatal(err)
	}
	want := []CommerceRefundDay{
		{Date: "2026-11-01", Currency: "JPY", Decimals: 0, Amount: 500, Count: 2},
		{Date: "2026-11-01", Currency: "USD", Decimals: 2, Amount: 102, Count: 2},
		{Date: "2026-11-01", Currency: "USD", Decimals: 2, Unknown: true, Amount: 200, Count: 1},
		{Date: "2026-11-01", Currency: "USD", Decimals: 3, Amount: 1234, Count: 1},
	}
	previous := []CommerceRefundDay{{Date: "2026-10-31", Currency: "USD", Decimals: 2, Amount: 0, Count: 1}}
	if !slices.Equal(r.Current.RefundsByDate, want) || !slices.Equal(r.Previous.RefundsByDate, previous) {
		t.Fatalf("current = %+v, previous = %+v", r.Current.RefundsByDate, r.Previous.RefundsByDate)
	}
}

func TestRefundReplayAcrossShopMidnight(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "America/New_York")
	insertNativeOrder(t, db, nativeOrder{store: store, id: 1, state: "completed", funds: "paid", total: "12", made: "2026-01-10T12:00:00Z"})
	input := orders.RefundInput{Amount: "3.25", IdempotencyKey: "manual-refund-replay"}
	for _, instant := range []string{"2026-01-12T04:59:59Z", "2026-01-12T05:00:00Z"} {
		svc := orders.New(orders.Deps{DB: db, Now: at(t, instant)})
		if _, err := svc.Refund(ctx, audit.Actor{StoreID: store}, 1, input); err != nil {
			t.Fatal(err)
		}
	}
	r, err := New(Deps{DB: db, Now: at(t, "2026-01-13T12:00:00Z")}).CommerceReport(ctx, store, ReportInput{Start: "2026-01-11", End: "2026-01-12"})
	if err != nil {
		t.Fatal(err)
	}
	want := []CommerceRefundDay{{Date: "2026-01-11", Currency: "USD", Decimals: 2, Amount: 325, Count: 1}}
	if !slices.Equal(r.Current.RefundsByDate, want) || len(r.Previous.RefundsByDate) != 0 ||
		r.Previous.Totals.Sales != 875 || r.Previous.Totals.Refunds != 325 || r.Current.Totals.Sales != 0 || r.Current.Totals.Refunds != 0 {
		t.Fatal(dump(r))
	}
}

// A changed contact address cannot split a buyer's order history, and a
// reused address cannot join a new profile to an erased one.
func TestCustomerCohortsFollowOrderProfiles(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "UTC")
	_, err := db.Exec(ctx, `INSERT INTO commerce.customers(id,email) VALUES(501,'first@example.test'),(502,'new@example.test');
 INSERT INTO commerce.orders(customer_id,order_state,billing_address,created_at) VALUES
 (501,'completed','{"email":"former@example.test"}','2026-01-09T12:00Z'),
 (501,'completed','{"email":"changed@example.test"}','2026-01-10T12:00Z'),
 (502,'completed','{"email":"changed@example.test"}','2026-01-10T13:00Z'),
 (502,'completed','{"email":"former@example.test"}','2026-01-10T14:00Z');
 UPDATE commerce.orders SET customer_id=NULL WHERE created_at='2026-01-10T14:00Z'`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Deps{DB: db, Now: at(t, "2026-01-12T12:00:00Z")}).CommerceReport(ctx, store, ReportInput{Start: "2026-01-10", End: "2026-01-10"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Current.Customers != (CommerceCustomers{New: 1, Returning: 1, UnknownOrders: 1}) {
		t.Fatalf("profile cohorts: %+v", r.Current.Customers)
	}
}

func TestEligibleOrdersWithoutShopMoney(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	shopSettings(t, db, store, "UTC")
	_, err := db.Exec(ctx, `INSERT INTO commerce.orders(order_state,payment_method,currency,price_decimals,total_amount,created_at) VALUES
 ('processing','merqa_test','USD',2,12,'2026-01-10T12:00Z'),
 ('refunded','stripe','USD',2,20,'2026-01-10T13:00Z'),
 ('cancelled','stripe','USD',2,14,'2026-01-10T13:00Z'),
 ('completed','stripe','USD',2,7,'2026-01-09T08:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(Deps{DB: db, Now: at(t, "2026-01-20T12:00:00Z")}).CommerceReport(ctx, store, ReportInput{Start: "2026-01-10", End: "2026-01-10"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Current.Totals.Orders != 2 || r.Previous.Totals.Orders != 1 || r.Current.Totals.Sales != 0 ||
		r.Current.Totals.AverageOrderValue != nil || len(r.Current.CurrencyGroups) != 1 ||
		r.Current.CurrencyGroups[0] != (CommerceCurrencyGroup{Currency: "USD", Decimals: 2, Unknown: true, Orders: 2, Sales: 3200}) {
		t.Fatalf("current %+v, groups %+v, previous %+v", r.Current.Totals, r.Current.CurrencyGroups, r.Previous.Totals)
	}
}
