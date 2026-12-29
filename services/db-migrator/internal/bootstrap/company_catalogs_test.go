package bootstrap

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestCompanyCatalogUpgrade(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 90))
	up(t)
	run(t, db, `INSERT INTO commerce.catalogs(catalog_id,currency,currency_decimals,position,properties)
 VALUES ('later','USD',2,2,'{}'),('first','USD',2,1,'{}');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
 (4,NULL,'Books','{}'),(5,4,'North','{"catalog":"first","terms":30}')`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 91))
	up(t)
	commerceAudit(t, db, true)
	holds(t, db, "legacy membership", `SELECT catalog_id='first' FROM commerce.company_catalog_assignments WHERE location_id=5`)
	run(t, db, `UPDATE commerce.company_records SET purchasing=purchasing||'{"catalog_ids":["first","later"]}' WHERE id=5;
 UPDATE commerce.catalogs SET position=3-position`)
	holds(t, db, "creation order", `SELECT array_agg(catalog_id ORDER BY created_at)=ARRAY['first','later'] FROM commerce.catalogs`)
	for query, constraint := range map[string]string{
		"DELETE FROM commerce.catalogs WHERE catalog_id='later'":                                                                                            "location_catalog",
		`UPDATE commerce.company_records SET purchasing='{"catalog":"first","catalog_ids":["first","missing"]}' WHERE id=5`:                                 "location_catalog",
		`UPDATE commerce.company_records SET purchasing='{"catalog":"first","catalog_ids":["later"]}' WHERE id=5`:                                           "location_catalog_list",
		`UPDATE commerce.company_records SET purchasing='{"catalog":"first","catalog_ids":["first","first"]}' WHERE id=5`:                                   "company_catalog_assignments_pkey",
		`UPDATE commerce.company_records SET purchasing=jsonb_build_object('catalog','first','catalog_ids',array_fill('first'::text,ARRAY[26])) WHERE id=5`: "location_catalog_list",
	} {
		_, err := db.Exec(t.Context(), query)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Fatalf("%s expected %s, got %v", query, constraint, err)
		}
	}
	down, err := os.ReadFile(filepath.Join(dir, "000091_company_catalogs.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(t.Context(), string(down)); err == nil {
		t.Fatal("downgrade lost assignments")
	}
	run(t, db, `UPDATE commerce.company_records SET purchasing=purchasing||'{"catalog_ids":["first"]}' WHERE id=5;
 DELETE FROM commerce.catalogs WHERE catalog_id='later'`)
	run(t, db, string(down))
	holds(t, db, "legacy policy restored", `SELECT purchasing='{"catalog":"first","terms":30}' FROM commerce.company_records WHERE id=5`)
}
