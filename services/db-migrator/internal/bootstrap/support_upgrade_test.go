package bootstrap

import "testing"

func TestSupportUpgradePreservesDownloads(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 48))
	up(t)
	run(t, db, `INSERT INTO commerce.digital_files (id,name,bytes,digest)
 VALUES(gen_random_uuid(),'book.pdf',4,encode(sha256('book'),'hex'))`)
	verify := func() {
		holds(t, db, "download and order attachment tables remain available", `SELECT EXISTS(
 SELECT FROM commerce.digital_files WHERE name='book.pdf' AND bytes=4 AND digest=encode(sha256('book'),'hex'))
 AND to_regclass('commerce.order_attachments') IS NOT NULL AND to_regclass('commerce.disputed_orders') IS NOT NULL`)
	}
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 52))
	up(t)
	verify()
	holds(t, db, "support access starts closed", `SELECT NOT EXISTS(SELECT FROM commerce.store_settings WHERE support_enabled OR support_installation_id IS NOT NULL)`)
	if err := Run([]string{"down", "4"}); err != nil {
		t.Fatal(err)
	}
	verify()
	holds(t, db, "back at pre-support schema", `SELECT version=48 AND NOT dirty AND to_regclass('commerce.support_messages') IS NULL FROM schema_migrations`)
	up(t)
	verify()
	holds(t, db, "reinstalled", `SELECT version=52 AND NOT dirty AND to_regclass('commerce.support_messages') IS NOT NULL FROM schema_migrations`)
}
