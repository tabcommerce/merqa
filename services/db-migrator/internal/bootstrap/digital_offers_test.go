package bootstrap

import (
	"strings"
	"testing"
)

func TestDigitalOfferMigration(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 78))
	up(t)
	run(t, db, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(10,'Book','book','active','variable');
 INSERT INTO commerce.product_variants(id,product_id) VALUES(11,10);
 INSERT INTO commerce.digital_files(id,name,bytes,digest) SELECT ('00000000-0000-0000-0000-00000000000'||n)::uuid,'book.pdf',4,repeat('0',64) FROM generate_series(1,2) n;
 INSERT INTO commerce.digital_offers(product_id,variant_id,files,override_files,max_downloads) VALUES
 (10,0,'{00000000-0000-0000-0000-000000000002,00000000-0000-0000-0000-000000000001}',false,3),
 (10,11,'{00000000-0000-0000-0000-000000000003}',true,5),
 (10,99,'{}',false,0)`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 79))
	reject := func(problem string) {
		t.Helper()
		if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), problem) {
			t.Fatalf("expected %s: %v", problem, err)
		}
		holds(t, db, "failed backfill is atomic", `SELECT version=78 AND NOT dirty AND to_regclass('commerce.digital_product_offers') IS NULL FROM schema_migrations`)
	}
	reject("unresolved digital offer")
	run(t, db, "DELETE FROM commerce.digital_offers WHERE variant_id=99")
	reject("unresolved digital file")
	run(t, db, "UPDATE commerce.digital_offers SET files='{00000000-0000-0000-0000-000000000001}' WHERE variant_id=11")
	up(t)
	holds(t, db, "bound to the original sale item", `SELECT count(*)=1 FROM commerce.digital_item_offers o
 JOIN commerce.sale_items s ON s.id=o.sale_item_id WHERE s.variant_id=11 AND o.override_files AND o.max_downloads=5`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "default and override retain order and limits", `SELECT count(*)=2 AND bool_and(
 (variant_id=0 AND max_downloads=3 AND files='{00000000-0000-0000-0000-000000000002,00000000-0000-0000-0000-000000000001}') OR
 (variant_id=11 AND max_downloads=5 AND override_files AND files='{00000000-0000-0000-0000-000000000001}'))
 FROM commerce.digital_offers`)
	up(t)
}
