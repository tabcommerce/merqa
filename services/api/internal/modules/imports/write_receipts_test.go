package imports

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
)

// A closed pairing releases its key while keeping the durable source mapping.
func TestReceiptSurvivesSessionEnd(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := t.Context()
	var run string
	err := db.QueryRow(ctx, `INSERT INTO migrator_runs(module,source_plugin,source_id,id,state) VALUES('session','woo',gen_random_uuid(),gen_random_uuid(),'expired') RETURNING id`).Scan(&run)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO commerce.migrator_receipts(run_id,source_kind,source_id,target_type,target_id,content_digest) VALUES($1,'woo','site1:321','order',123,sha256('xyz'::bytea))`, run)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `DELETE FROM migrator_runs WHERE id=$1`, run)
	if err != nil {
		t.Fatal(err)
	}
	var released bool
	if err = db.QueryRow(ctx, `SELECT run_id IS NULL FROM commerce.migrator_receipts WHERE target_id=123`).Scan(&released); err != nil || !released {
		t.Fatal(released, err)
	}
}
