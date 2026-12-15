package bootstrap

import (
	"bytes"
	"testing"
)

// ownerCleanup is the version of the owner_metafield_cleanup migration.
const ownerCleanup = 18

// A store that ran the previous release loses the documents of pages, articles and customers it no
// longer has, gets their quota back, and from then on a deleted owner takes its document with it.
func TestUpgradeRemovesOwnerlessContentAndCustomerDocuments(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, ownerCleanup-1))
	up(t)
	run(t, db, `
INSERT INTO public.store_identity(store_id) VALUES ('11111111-1111-4111-8111-111111111111');
INSERT INTO commerce.content_entries(id,kind,blog_id,title,slug,status) VALUES
 (1,'page',NULL,'About','about','publish'),(4,'blog',NULL,'News','news','publish'),(6,'article',4,'Hello','hello','publish');
INSERT INTO commerce.customers(id,email) VALUES (1,'ada@example.test');
INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES (1,'Mug','mug','active','simple');
INSERT INTO commerce.native_metafield_documents(id,source_id,owner_type,owner_id,values_json) VALUES
 (1,'11111111-1111-4111-8111-111111111111','page',1,'{"custom":{"note":"kept"}}'),
 (2,'11111111-1111-4111-8111-111111111111','page',6,'{"custom":{"note":"an article id is not a page"}}'),
 (3,'11111111-1111-4111-8111-111111111111','article',6,'{"custom":{"note":"kept"}}'),
 (4,'11111111-1111-4111-8111-111111111111','article',90,'{"custom":{"note":"<gone>"}}'),
 (5,'11111111-1111-4111-8111-111111111111','customer',1,'{"custom":{"vip":"kept"}}'),
 (6,'11111111-1111-4111-8111-111111111111','customer',97,'{"custom":{"vip":"gone"}}'),
 (7,'22222222-2222-4222-8222-222222222222','customer',97,'{"custom":{"vip":"another source"}}'),
 (8,'11111111-1111-4111-8111-111111111111','shop',0,'{"custom":{"motto":"kept"}}'),
 (9,'11111111-1111-4111-8111-111111111111','product',1,'{"custom":{"material":"clay"}}');
INSERT INTO commerce.custom_data_commands(operation,idempotency_key,request_digest,result_id,result_revision,result_json,expires_at) VALUES
 ('metafields.patch','live-orphan',decode(repeat('ab',32),'hex'),6,1,'{"id":6}',now()+interval '1 day'),
 ('metafields.patch','old-orphan',decode(repeat('ab',32),'hex'),4,1,'{"id":4}',now()-interval '1 day'),
 ('metafields.patch','live-kept',decode(repeat('ab',32),'hex'),5,1,'{"id":5}',now()+interval '1 day');
INSERT INTO commerce.extension_usage(used_rows,used_bytes) VALUES (9, 1000);`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, ownerCleanup))
	up(t)

	holds(t, db, "this store's ownerless page, article and customer documents are gone, every other one stays",
		`SELECT array_agg(id ORDER BY id) = ARRAY[1,3,5,7,8,9]::bigint[] FROM commerce.native_metafield_documents`)
	holds(t, db, "a removed document's receipts no longer replay it", `SELECT count(*) = 2
 AND bool_or(idempotency_key = 'live-orphan' AND result_id = 0 AND result_json IS NULL)
 AND bool_or(idempotency_key = 'live-kept' AND result_id = 5) FROM commerce.custom_data_commands`)
	// {"custom":{"note":"an article id is not a page"}} 49, {"custom":{"note":"<gone>"}} 40, {"custom":{"vip":"gone"}} 24.
	holds(t, db, "their quota is released", `SELECT (used_rows, used_bytes) = (6, 1000 - 49 - 38 - 25) FROM commerce.extension_usage`)

	run(t, db, `DELETE FROM commerce.content_entries WHERE id IN (1, 6)`)
	run(t, db, `DELETE FROM commerce.customers WHERE id = 1`)
	run(t, db, `DELETE FROM commerce.products WHERE id = 1`)
	holds(t, db, "a deleted owner takes its document", `SELECT array_agg(id ORDER BY id) = ARRAY[7,8]::bigint[] FROM commerce.native_metafield_documents`)
	// Four documents of 26, 26, 25 and 30 bytes.
	holds(t, db, "and its quota", `SELECT (used_rows, used_bytes) = (2, 1000 - 49 - 38 - 25 - 26 - 26 - 25 - 30) FROM commerce.extension_usage`)
	holds(t, db, "and its receipt", `SELECT result_id = 0 FROM commerce.custom_data_commands WHERE idempotency_key = 'live-kept'`)
}

// Rolling the migration back returns the previous release's schema.
func TestDowngradeRestoresTheSchemaBeforeOwnerCleanup(t *testing.T) {
	old, dir, oldDSN := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, ownerCleanup-1))
	up(t)
	want := schemaDump(t, oldDSN)
	old.Close()

	_, dir, dsn := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, ownerCleanup))
	up(t)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	if got := schemaDump(t, dsn); !bytes.Equal(want, got) {
		t.Fatalf("schema after down differs from the previous release (%d and %d bytes)", len(want), len(got))
	}
}
