package products

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestNativeProductGetAndTermFilters(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	peerDB := pgtest.IsolatedPool(t)
	other := pgtest.Store(t, peerDB)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,regular_price) VALUES (7,'Mug','mug','simple','active',false,12.5), (8,'Other','other','simple','draft',true,null)`,
		`INSERT INTO commerce.product_brands(id,name) VALUES(4,'Northwind')`,
		`INSERT INTO commerce.product_tags(id,name) VALUES(5,'sale')`,
		`INSERT INTO commerce.product_brand_links(product_id,brand_id) VALUES(7,4)`,
		`INSERT INTO commerce.product_tag_links(product_id,tag_id) VALUES(7,5)`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db})
	p, err := s.Get(ctx, store, 7)
	if err != nil || p.Status != "private" || p.Publication.OnlineStore || p.Price != "12.5" || len(p.Tags) != 1 || p.Tags[0].Name != "sale" {
		t.Fatalf("product %+v: %v", p, err)
	}
	if _, err = New(Deps{DB: peerDB}).Get(ctx, other, 7); err == nil {
		t.Fatal("cross-store read succeeded")
	}
	in := ListQuery{Page: 1, PerPage: 1, Brand: 4, Tag: 5}
	rows, res, err := s.List(ctx, store, in)
	if err != nil || len(rows) != 1 || res.Total != 1 || rows[0].Brands[0].Name != "Northwind" {
		t.Fatalf("list %+v %+v: %v", rows, res, err)
	}
	in.Page = 2
	rows, res, err = s.List(ctx, store, in)
	if err != nil || len(rows) != 0 || res.Total != 1 {
		t.Fatalf("past end %+v %+v: %v", rows, res, err)
	}
}

// Units sold follow the sales report: paid orders and every variant, less refunded units.
func TestNativeProductUnitsSold(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (7,'Mug','mug','variable','active'),(8,'Cap','cap','simple','active')`,
		`INSERT INTO commerce.orders(id,checkout_id,order_state,funds_state,payment_method) VALUES
 (1,gen_random_uuid(),'processing','captured','stripe'),(2,gen_random_uuid(),'completed','captured',NULL),(3,gen_random_uuid(),'pending','unpaid','stripe'),
 (4,gen_random_uuid(),'cancelled','unpaid','stripe'),(5,gen_random_uuid(),'processing','captured','merqa_test'),(6,gen_random_uuid(),'refunded','refunded','stripe')`,
		`INSERT INTO commerce.order_lines(order_id,product_id,variant_id,quantity) VALUES
 (1,7,71,3),(1,7,72,2),(2,7,71,4),(3,7,71,10),(4,7,71,20),(5,7,71,40),(6,7,71,5),(1,NULL,NULL,9)`,
		`INSERT INTO commerce.order_refunds(id,order_id) VALUES(1,1),(6,6)`,
		`INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
         SELECT order_id,order_id,id,CASE order_id WHEN 1 THEN 1 ELSE 5 END,0,0 FROM commerce.order_lines WHERE order_id IN (1,6) AND variant_id=71`,
	} {
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := New(Deps{DB: db})
	for id, want := range map[int64]int{7: 48, 8: 0} {
		if p, err := s.Get(ctx, store, id); err != nil || p.TotalSales != want {
			t.Errorf("product %d: %d sold, want %d: %v", id, p.TotalSales, want, err)
		}
	}
	both, err := s.BatchRead(ctx, store, []int64{7, 8})
	if err != nil || len(both) != 2 || both[0].TotalSales != 48 || both[1].TotalSales != 0 {
		t.Errorf("read together: %+v: %v", both, err)
	}
}

func TestVariantListAvailability(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	s := New(Deps{DB: db})
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (7,'Tote','tote','variable','active');
 INSERT INTO commerce.product_variants(id,product_id,status,manage_stock,regular_price) VALUES (8,7,'publish',true,29),(9,7,'publish',true,29),(10,7,'private',false,29);
 INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(7),(8),(9);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(8,1,0),(9,1,0),(7,1,4)`)
	check := func(status string, qty int) {
		t.Helper()
		rows, res, err := s.List(ctx, store, ListQuery{Page: 1, PerPage: 1, StockStatus: status})
		if err != nil || res.Total != 1 || len(rows) != 1 || rows[0].StockStatus != status || rows[0].StockQuantity == nil || *rows[0].StockQuantity != qty {
			t.Fatalf("expected %s qty %d, got %+v %v", status, qty, rows, err)
		}
	}
	check("outofstock", 0)
	exec("UPDATE commerce.product_variants SET backorders='yes' WHERE id=9")
	check("onbackorder", 0)
	exec("UPDATE commerce.stock_balances SET quantity=3 WHERE owner_id=8")
	check("instock", 3)
	exec("INSERT INTO commerce.stock_holds(owner_id,location_id,quantity) VALUES(8,1,2)")
	check("instock", 1)
	exec("INSERT INTO commerce.stock_locations(location_id,rank,active) VALUES (99,99,false); INSERT INTO commerce.stock_balances VALUES(8,99,15); INSERT INTO commerce.stock_holds(owner_id,location_id,quantity) VALUES(8,99,12)")
	check("instock", 1)
	if _, err := db.Exec(ctx, "UPDATE commerce.product_variants SET manage_stock=false WHERE id=8"); err == nil {
		t.Fatal("stopped tracking a variant that has active reservations")
	}
	exec("DELETE FROM commerce.stock_holds WHERE owner_id=8")
	exec("UPDATE commerce.products SET manage_stock=true WHERE id=7; UPDATE commerce.product_variants SET manage_stock=false WHERE product_id=7")
	check("instock", 4)
}

func TestTrackedAvailabilityIgnoresStaleStatus(t *testing.T) {
	db := pgtest.DB(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	s := New(Deps{DB: db})
	_, err := db.Exec(ctx, `INSERT INTO commerce.products(id,title,slug,product_kind,status,manage_stock,stock_status,backorders) VALUES
 (10,'Jar','jar','simple','active',true,'instock','no'),
 (11,'Pot','pot','simple','active',true,'instock','notify'),
 (12,'Cup','cup','simple','active',true,'outofstock','no'),
 (13,'Tote','tote','variable','active',false,'instock','no');
 INSERT INTO commerce.product_variants(id,product_id,status,manage_stock,stock_status) VALUES(14,13,'publish',true,'instock');
 INSERT INTO commerce.stock_locations(location_id,rank) VALUES(1,1);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(10),(11),(12),(14);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(10,1,0),(11,1,0),(12,1,1),(14,1,0)`)
	if err != nil {
		t.Fatal(err)
	}
	for status, want := range map[string]int{"outofstock": 2, "onbackorder": 1, "instock": 1} {
		rows, page, err := s.List(ctx, store, ListQuery{Page: 1, PerPage: 1, StockStatus: status})
		if err != nil || page.Total != want || len(rows) != 1 || rows[0].StockStatus != status {
			t.Errorf("products %s: total %d, rows %+v, %v", status, page.Total, rows, err)
		}
	}
	for view, want := range map[string]map[int64]string{"outofstock": {10: "outofstock", 14: "outofstock"}, "low": {12: "instock"}, "tracked": {10: "outofstock", 11: "onbackorder", 12: "instock", 14: "outofstock"}} {
		page, err := s.ListInventory(ctx, store, InventoryQuery{Page: 1, PerPage: 10, View: view})
		if err != nil || page.Total != len(want) || len(page.Items) != len(want) {
			t.Errorf("inventory %s: %+v %v", view, page, err)
		}
		for _, item := range page.Items {
			if want[item.ID] != item.StockStatus {
				t.Errorf("%s: unexpected item %+v", view, item)
			}
		}
	}
}
