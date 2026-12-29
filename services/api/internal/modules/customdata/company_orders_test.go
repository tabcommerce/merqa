package customdata

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestCompanyOrderSummary(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	// The companies share a name and a contact. Only the order's location
	// identifies which company purchased it, even after a name change.
	exec(`INSERT INTO commerce.store_settings(currency,price_decimals) VALUES('EUR',2);
 INSERT INTO commerce.customers(id,email) VALUES(31,'buyer@example.test');
 INSERT INTO commerce.company_records(id,name,main_contact_id) VALUES(10,'Books',31),(20,'Books',31);
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
 (11,10,'North','{"buyers":{"31":"ordering"}}'),(12,10,'South','{"buyers":{"31":"admin"}}'),
 (21,20,'North','{"buyers":{}}');
 INSERT INTO commerce.orders(customer_id,order_state,paid_at,currency,price_decimals,exchange_rate,
                             shop_currency,shop_price_decimals,total_amount,refunded_total,business_purchase) VALUES
 (31,'processing',now(),'EUR',2,'1','EUR',2,12.34,2.10,'{"location_id":"11","company":"Old name"}'),
 (31,'completed',now(),'USD',2,'2','EUR',2,100,0,'{"location_id":"12"}'),
 (31,'pending',NULL,'EUR',2,'1','EUR',2,99,0,'{"location_id":"12"}'),
 (31,'checkout-draft',NULL,'EUR',2,'1','EUR',2,85,0,'{"location_id":"11"}'),
 (31,'completed',now(),'EUR',2,'1','EUR',2,13.46,0,'{"location_id":"21"}'),
 (31,'completed',now(),'EUR',2,'1','EUR',2,10,0,'{}')`)

	w := Metaobjects{DB: db}
	read := func(includeOrders bool) []CompanyRecord {
		t.Helper()
		var page CompanyPage
		in := CompanyQuery{Parent: "0", OnlyID: "0", After: "0", IncludeOrders: includeOrders}
		if err := w.read(ctx, store, "companies/list", &in, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Nodes) != 2 || page.Nodes[0].ID != "10" || page.Nodes[1].ID != "20" {
			t.Fatalf("unexpected companies: %+v", page.Nodes)
		}
		return page.Nodes
	}
	withoutOrders := read(false)
	if withoutOrders[0].OrderSummary != nil || withoutOrders[1].OrderSummary != nil {
		t.Fatal("company directory exposed order data without order access")
	}
	if !withoutOrders[0].OrderingApproved || withoutOrders[1].OrderingApproved {
		t.Fatal("a main contact without a location grant must not authorize purchasing")
	}
	check := func(record CompanyRecord, orders, drafts int64, sales string) {
		t.Helper()
		s := record.OrderSummary
		if s == nil || s.TotalOrders != orders || s.DraftOrders != drafts || s.TotalSales != sales || s.Currency != "EUR" {
			t.Fatalf("company %s: got %+v, want %d orders, %d drafts, sales %q EUR", record.ID, s, orders, drafts, sales)
		}
	}
	rows := read(true)
	// EUR 12.34 less 2.10 refunded, plus USD 100 at 2 USD/EUR.
	check(rows[0], 3, 1, "60.24")
	check(rows[1], 1, 0, "13.46")
	exec(`INSERT INTO commerce.company_records(id,parent_id,name) VALUES(13,10,'West')`)
	var locations CompanyPage
	in := CompanyQuery{Parent: "10", OnlyID: "0", After: "0", IncludeOrders: true}
	if err := w.read(ctx, store, "companies/list", &in, &locations); err != nil {
		t.Fatal(err)
	}
	if len(locations.Nodes) != 3 {
		t.Fatalf("expected three locations, got %d", len(locations.Nodes))
	}
	check(locations.Nodes[0], 1, 1, "10.24")
	check(locations.Nodes[1], 2, 0, "50.00")
	check(locations.Nodes[2], 0, 0, "0")
	if !locations.Nodes[0].OrderingApproved || locations.Nodes[2].OrderingApproved {
		t.Fatal("ordering access must be location-specific")
	}
	exec(`UPDATE commerce.company_records SET purchasing='{"buyers":{}}' WHERE id=11`)
	if !read(false)[0].OrderingApproved {
		t.Fatal("a remaining location admin can still order")
	}
	exec(`UPDATE commerce.company_records SET purchasing='{"buyers":{}}' WHERE id=12;
 INSERT INTO commerce.orders(order_state,paid_at,currency,total_amount,business_purchase)
 VALUES('completed',now(),'USD',12,'{"location_id":"11"}')`)
	rows = read(true)
	if rows[0].OrderingApproved {
		t.Fatal("purchasing remained approved after all grants were removed")
	}
	// A paid order without a frozen shop amount makes the total unknown.
	// The counts and unrelated companies remain reliable.
	check(rows[0], 4, 1, "")
	check(rows[1], 1, 0, "13.46")
}
