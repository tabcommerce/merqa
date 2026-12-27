package feeds

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

func TestFeedAvailabilityMatchesInventory(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	exec := func(s string) {
		t.Helper()
		if _, e := db.Exec(ctx, s); e != nil {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO commerce.store_settings(id,currency) VALUES(1,'USD');
 INSERT INTO commerce.products(id,title,slug,product_kind,status,online_store,manage_stock,regular_price,stock_status)
 VALUES(10,'Hat','hat','variable','active',true,true,30,'instock');
 INSERT INTO commerce.product_variants(id,product_id,status,regular_price) VALUES(11,10,'publish',30),(12,10,'publish',30);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(10);
 INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(0,0,false),(1,1,true),(2,2,false);
 INSERT INTO commerce.stock_balances VALUES(10,0,-1),(10,1,5),(10,2,50);
 INSERT INTO commerce.stock_holds(owner_id,location_id,quantity,expires_at) VALUES(10,1,2,NULL),(10,1,5,now()-interval '1 day'),(10,2,50,NULL)`)
	check := func(want string) {
		t.Helper()
		rows, e := sqlc.New(db).FeedCatalogPage(ctx, 10)
		if e != nil || len(rows) != 2 {
			t.Fatal(e, len(rows))
		}
		for _, row := range rows {
			var p feedProduct
			if e := json.Unmarshal(row.Doc, &p); e != nil || p.Stock != want {
				t.Errorf("item %d stock %s, want %s (%v)", row.EntityID, p.Stock, want, e)
			}
		}
	}
	check("instock")
	exec("UPDATE commerce.stock_balances SET quantity=3 WHERE owner_id=10 AND location_id=1")
	check("outofstock")
	exec("UPDATE commerce.products SET backorders='yes' WHERE id=10")
	check("onbackorder")
}
