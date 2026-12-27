package bootstrap

import "testing"

func TestCatalogRelations(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 79))
	up(t)
	run(t, db, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(1,'Tea','tea','active','simple'),(2,'Cup','cup','active','variable');
 INSERT INTO commerce.product_variants(id,product_id) VALUES (3,2);
 INSERT INTO commerce.catalog_settings(catalogs) VALUES('[{"id":"eur","currency":"EUR","currency_decimals":2,"product_ids":[1],"excluded_variants":[{"product_id":2,"variant_ids":[3]}],"market_ids":["fr"]}]');
 INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price,quantity_prices) SELECT 'eur',id,'1.23','[{"minimum_quantity":3,"price":"1.09"}]' FROM commerce.sale_items WHERE product_id=1`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 80))
	up(t)
	holds(t, db, "typed price and tier", `SELECT p.price_minor=123 AND b.price_minor=109 AND b.minimum_quantity=3 FROM commerce.catalog_prices p JOIN commerce.catalog_price_tiers b USING(catalog_id,sale_item_id)`)
	holds(t, db, "catalog membership", `SELECT c.currency='EUR' AND c.currency_decimals=2 AND p.product_id=1 AND m.market_id='fr' AND i.variant_id=3 FROM commerce.catalogs c JOIN commerce.catalog_products p USING(catalog_id) JOIN commerce.catalog_markets m USING(catalog_id) JOIN commerce.catalog_exclusions x USING(catalog_id) JOIN commerce.sale_items i ON i.id=x.sale_item_id`)
	run(t, db, `INSERT INTO commerce.company_records(id,name) VALUES (1,'Company');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES(2,1,'Location','{"catalog":"eur"}')`)
	for _, sql := range []string{
		"DELETE FROM commerce.catalogs WHERE catalog_id='eur'",
		`UPDATE commerce.company_records SET purchasing='{"catalog":"missing"}' WHERE id=2`,
		"UPDATE commerce.catalogs SET currency='JPY'",
		"UPDATE commerce.catalog_prices SET catalog_id='other'",
		"UPDATE commerce.catalog_price_tiers SET price_minor=124",
		"UPDATE commerce.catalog_exclusions SET sale_item_id=(SELECT id FROM commerce.sale_items WHERE product_id=1)",
	} {
		if _, err := db.Exec(t.Context(), sql); err == nil {
			t.Fatalf("accepted %s", sql)
		}
	}
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "rollback preserves money", `SELECT price='1.23' AND quantity_prices->0->>'price'='1.09' FROM commerce.catalog_prices`)
	up(t)
}
