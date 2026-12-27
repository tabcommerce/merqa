package products

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"tabcommerce.io/platform/pgtest"
)

func TestSaleItemOwnership(t *testing.T) {
	ctx, db := t.Context(), pgtest.Pool(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	item := func(product, variant int) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := db.QueryRow(ctx, `SELECT id FROM commerce.sale_items WHERE product_id=$1 AND variant_id IS NOT DISTINCT FROM nullif($2::bigint,0)`, product, variant).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exec(`INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES
	(10,'Hat','hat','active','simple'),(20,'Shirt','shirt','active','variable');
	INSERT INTO commerce.product_variants(id,product_id) VALUES(21,20);
	INSERT INTO commerce.catalog_settings DEFAULT VALUES; SELECT commerce.replace_catalogs('[{"id":"retail","currency":"EUR","currency_decimals":2}]')`)
	simple, variant := item(10, 0), item(20, 21)
	exec(`INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor)
	VALUES('retail',$1,'10'),('retail',$2,'20')`, simple, variant)
	exec(`UPDATE commerce.products SET title='Shirt 2' WHERE id=20`)
	if item(20, 21) != variant {
		t.Fatal("editing the product changed its sale identity")
	}
	exec(`UPDATE commerce.products SET product_kind='variable' WHERE id=10`)
	for _, sql := range []string{
		"DELETE FROM commerce.sale_items WHERE variant_id=21",
		"UPDATE commerce.sale_items SET product_id=10 WHERE variant_id=21",
		"INSERT INTO commerce.sale_items(product_id) VALUES (10)",
		"INSERT INTO commerce.sale_items(product_id,variant_id) VALUES (20,999)",
		"INSERT INTO commerce.catalog_prices(catalog_id,sale_item_id,price_minor) VALUES('retail',gen_random_uuid(),'1')",
	} {
		_, err := db.Exec(ctx, sql)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "23503" {
			t.Fatalf("wanted foreign key violation: %s: %v", sql, err)
		}
	}
	exec(`DELETE FROM commerce.product_variants WHERE id=21;
	INSERT INTO commerce.product_variants(id,product_id) VALUES(21,20);
	UPDATE commerce.products SET product_kind='simple' WHERE id=10`)
	if item(10, 0) == simple || item(20, 21) == variant {
		t.Fatal("recreated item inherited retired identity")
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.catalog_prices").Scan(&n); err != nil || n != 0 {
		t.Fatalf("retired prices: %d, %v", n, err)
	}
}
