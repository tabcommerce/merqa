package bootstrap

import (
	"bytes"
	"testing"
)

// manageStock is the version of the manage_stock_required migration.
const manageStock = 23

// Products and variants the previous release left without manage_stock did not track stock: every reader
// took NULL as false. The upgrade stores false for them, keeps what the others say, and afterwards a row
// that names nothing does not track stock and NULL is refused.
func TestUpgradeStoresWhetherEveryItemTracksStock(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, manageStock-1))
	up(t)
	run(t, db, `INSERT INTO commerce.products(id,title,slug,status,product_kind,manage_stock) VALUES
		(1,'unset','p1','active','simple',NULL),(2,'tracked','p2','active','simple',true),
		(3,'untracked','p3','active','simple',false),(4,'variable','p4','active','variable',NULL)`)
	run(t, db, `INSERT INTO commerce.product_variants(id,product_id,manage_stock) VALUES (41,4,NULL),(42,4,true),(43,4,false)`)
	versions := `SELECT coalesce(sum(version),0) FROM (SELECT version FROM commerce.products UNION ALL SELECT version FROM commerce.product_variants) v`
	var before, after int64
	if err := db.QueryRow(t.Context(), versions).Scan(&before); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MIGRATIONS_DIR", through(t, dir, manageStock))
	up(t)
	holds(t, db, "every product says whether it tracks stock", `SELECT array_agg(manage_stock ORDER BY id) = ARRAY[false,true,false,false] FROM commerce.products`)
	holds(t, db, "every variant says whether it tracks stock", `SELECT array_agg(manage_stock ORDER BY id) = ARRAY[false,true,false] FROM commerce.product_variants`)
	if err := db.QueryRow(t.Context(), versions).Scan(&after); err != nil || after != before {
		t.Fatalf("row versions moved from %d to %d: %v", before, after, err)
	}
	run(t, db, `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES (5,'new','p5','draft','simple')`)
	run(t, db, `INSERT INTO commerce.product_variants(id,product_id) VALUES (44,4)`)
	holds(t, db, "a row that names nothing does not track stock", `SELECT (SELECT manage_stock FROM commerce.products WHERE id=5) = false
		AND (SELECT manage_stock FROM commerce.product_variants WHERE id=44) = false`)
	for _, stmt := range []string{
		`UPDATE commerce.products SET manage_stock=NULL WHERE id=1`,
		`UPDATE commerce.product_variants SET manage_stock=NULL WHERE id=41`,
	} {
		if _, err := db.Exec(t.Context(), stmt); err == nil {
			t.Errorf("accepted: %s", stmt)
		}
	}
}

func TestDowngradeRestoresTheSchemaBeforeRequiredManageStock(t *testing.T) {
	old, dir, oldDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, manageStock-1))
	up(t)
	want := schemaDump(t, oldDSN)
	old.Close()

	_, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, manageStock))
	up(t)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	if got := schemaDump(t, dsn); !bytes.Equal(want, got) {
		t.Fatalf("schema after down differs from the previous release (%d and %d bytes)", len(want), len(got))
	}
}
