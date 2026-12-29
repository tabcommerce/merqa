package bootstrap

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestCompanyProfileUpgrade(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 89))
	up(t)
	run(t, db, `INSERT INTO commerce.customers(id,email) VALUES(20,'buyer@example.test');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES
 (4,NULL,'Books','{}'),(5,4,'North','{"buyers":{"20":"admin"},"terms":30}')`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 90))
	up(t)
	commerceAudit(t, db, true)
	run(t, db, "ALTER TABLE commerce.company_records RENAME COLUMN note TO missing_note")
	commerceAudit(t, db, false)
	run(t, db, "ALTER TABLE commerce.company_records RENAME COLUMN missing_note TO note")
	holds(t, db, "legacy policy intact", `SELECT parent_id=4 AND revision=1 AND purchasing->'buyers'->>'20'='admin' AND purchasing->>'terms'='30' AND billing_address='{}' FROM commerce.company_records WHERE id=5`)
	// External IDs are unique within a kind, but a company and its first
	// location can use the same identifier.
	run(t, db, "UPDATE commerce.company_records SET external_id='Books'")
	for query, constraint := range map[string]string{
		"INSERT INTO commerce.company_records(name,external_id) VALUES('Other','BOOKS')":             "company_external_id",
		"INSERT INTO commerce.company_records(name,parent_id,external_id) VALUES('Other',4,'books')": "company_external_id",
		"UPDATE commerce.company_records SET main_contact_id=20 WHERE id=5":                          "company_profile_kind",
		"UPDATE commerce.company_records SET tax_id='TX' WHERE id=4":                                 "company_profile_kind",
		"UPDATE commerce.company_records SET main_contact_id=999 WHERE id=4":                         "company_records_main_contact_id_fkey",
	} {
		_, err := db.Exec(t.Context(), query)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != constraint {
			t.Fatalf("%s: expected %s, got %v", query, constraint, err)
		}
	}
	run(t, db, "UPDATE commerce.company_records SET external_id=''")
	// Exercise the destructive guard without leaving the migrator's version
	// dirty after an intentionally rejected down step.
	down, err := os.ReadFile(filepath.Join(dir, "000090_company_profiles.down.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for field, edit := range map[string]string{
		"contact":  "main_contact_id=20 WHERE id=4",
		"billing":  `billing_address='{"city":"Berlin"}' WHERE id=5`,
		"note":     "note='Wholesale' WHERE id=4",
		"external": "external_id='B1' WHERE id=4",
		"tax":      "tax_id='TX' WHERE id=5",
	} {
		t.Run(field, func(t *testing.T) {
			tx, err := db.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(t.Context())
			if _, err := tx.Exec(t.Context(), "UPDATE commerce.company_records SET "+edit); err != nil {
				t.Fatal(err)
			}
			_, err = tx.Exec(t.Context(), string(down))
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "P0001" || pgErr.Message != "Company profile data still exists" {
				t.Fatalf("expected downgrade to refuse profile data, got %v", err)
			}
		})
	}
	run(t, db, "UPDATE commerce.company_records SET main_contact_id=20 WHERE id=4")
	run(t, db, "DELETE FROM commerce.customers WHERE id=20")
	holds(t, db, "contact and role revoked", `SELECT bool_and(main_contact_id IS NULL AND revision=2 AND NOT coalesce(purchasing->'buyers' ? '20',false)) FROM commerce.company_records`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "original purchasing settings survive rollback", `SELECT purchasing->>'terms'='30' FROM commerce.company_records WHERE id=5`)
	up(t)
}
