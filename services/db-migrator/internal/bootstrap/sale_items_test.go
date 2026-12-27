package bootstrap

import (
	"strings"
	"testing"

	"tabcommerce.io/platform/schemaversion"
)

func TestSaleItemPriceMigration(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 72))
	up(t)
	run(t, db, `INSERT INTO commerce.products(id,title,slug,status,product_kind)
		VALUES (10,'Shirt','shirt','active','variable'),(20,'Tea','tea','active','simple');
		INSERT INTO commerce.product_variants(id,product_id) VALUES (11,10);
		INSERT INTO commerce.catalog_settings(catalogs) VALUES('[{"id":"retail"}]');
		INSERT INTO commerce.catalog_prices(catalog_id,concrete_id,price)
		VALUES('retail',11,'3.00'),('retail',20,'5.00'),('retail',99,'7.00')`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 73))
	if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "unresolved catalog price") {
		t.Fatalf("expected rejection before orphaned prices could be reassigned: %v", err)
	}
	if v, dirty, err := schemaversion.Applied(t.Context(), db); err != nil || dirty || v != 72 {
		t.Fatalf("failed backfill left version %d, dirty=%t: %v", v, dirty, err)
	}
	holds(t, db, "unresolved prices are retained for review", `SELECT count(*)=3 FROM commerce.catalog_prices`)
	run(t, db, `DELETE FROM commerce.catalog_prices WHERE concrete_id=99`)
	up(t)
	holds(t, db, "prices bound to default and variant sale items",
		`SELECT count(*)=2 AND bool_and((s.product_id=10 AND s.variant_id=11 AND p.price='3.00')
		OR (s.product_id=20 AND s.variant_id IS NULL AND p.price='5.00'))
		FROM commerce.catalog_prices p JOIN commerce.sale_items s ON s.id=p.sale_item_id`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "downgrade restores original target IDs", `SELECT array_agg(concrete_id ORDER BY concrete_id)=ARRAY[11,20]::bigint[] FROM commerce.catalog_prices`)
	up(t)
}
