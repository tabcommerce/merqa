package products

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestContentCommitsEnqueuePurge(t *testing.T) {
	db := pgtest.DB(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, "INSERT INTO commerce.catalog_settings DEFAULT VALUES ON CONFLICT DO NOTHING; INSERT INTO commerce.catalogs VALUES('base','EUR',2,1,'{}')"); err != nil {
		t.Fatal(err)
	}
	mutations := []string{
		"INSERT INTO commerce.products(title,slug,status,product_kind) VALUES('Shirt','shirt','active','simple')",
		"INSERT INTO commerce.collections(mode) VALUES('manual')",
		"INSERT INTO commerce.content_entries(kind,status) VALUES('page','publish')",
		"INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor) SELECT 'base',id,'20' FROM commerce.sale_items WHERE product_id=1",
		"INSERT INTO commerce.catalog_price_tiers SELECT catalog_id,sale_item_id,2,10 FROM commerce.catalog_prices",
		"INSERT INTO commerce.stock_owners(owner_id) VALUES(1)",
		"INSERT INTO commerce.stock_locations(location_id,rank) VALUES(7,7)",
		"INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(1,7,10)",
		"INSERT INTO commerce.stock_holds(owner_id,location_id,quantity) VALUES(1,7,1)",
		"UPDATE commerce.stock_holds SET expires_at=now()+interval '1 minute'",
		"DELETE FROM commerce.stock_holds",
		"INSERT INTO themes(name,role) VALUES('Live','main')",
		"INSERT INTO store_markets(markets) VALUES ('[]')",
		"UPDATE store_markets SET markets='[{}]'",
		"UPDATE stores SET password_enabled=true",
		"UPDATE stores SET edge_paused=true",
		"UPDATE stores SET edge_paused=false",
	}
	for i, stmt := range mutations {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, "SET LOCAL merqa.cdn_purge='on'"); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
		var inside int
		if err = tx.QueryRow(ctx, "SELECT count(*) FROM commerce.cdn_purge_outbox").Scan(&inside); err != nil || inside != i+1 {
			t.Fatalf("mutation %q staged %d: %v", stmt, inside, err)
		}
		if _, err = tx.Exec(ctx, "UPDATE stores SET name='Shop'"); err != nil {
			t.Fatal(err)
		}
		var count int
		if err = db.QueryRow(ctx, "SELECT count(*) FROM commerce.cdn_purge_outbox").Scan(&count); err != nil || count != i {
			t.Fatalf("before commit %d: %d %v", i, count, err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err = db.QueryRow(ctx, "SELECT count(*) FROM commerce.cdn_purge_outbox WHERE status='pending'").Scan(&count); err != nil || count != i+1 {
			t.Fatalf("after commit %d: %d %v", i, count, err)
		}
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL merqa.cdn_purge='on'; UPDATE stores SET name='rolled back'"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM commerce.cdn_purge_outbox").Scan(&count); err != nil || count != len(mutations) {
		t.Fatalf("rollback: %d %v", count, err)
	}

}
