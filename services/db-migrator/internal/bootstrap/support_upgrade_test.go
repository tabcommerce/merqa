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

func TestSupportOperationsUpgrade(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 53))
	up(t)
	run(t, db, `WITH c AS (
 INSERT INTO commerce.support_conversations(visitor_hash,version,needs_reply) VALUES(sha256('waiting'),1,true) RETURNING id)
 INSERT INTO commerce.support_messages(conversation_id,seq,actor_kind,actor_id,action,body,client_key,digest)
 SELECT c.id,1,'guest',c.id,'message','蓝牙耳机','initial',sha256('body') FROM c`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 57))
	check := func() {
		up(t)
		holds(t, db, "unanswered conversations backfilled with unchanged retention", `SELECT EXISTS(
 SELECT FROM commerce.support_waiting w JOIN commerce.support_messages m USING(conversation_id)
 WHERE m.created_at>commerce.support_cutoff(now()) AND commerce.support_bigrams(m.body) @> ARRAY['耳机'])
 AND (SELECT retention_days=90 FROM commerce.support_capacity)
 AND (SELECT NOT paused FROM commerce.support_duty)`)
	}
	check()
	if err := Run([]string{"down", "4"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "original history restored at v53", `SELECT version=53 AND NOT dirty AND EXISTS(SELECT FROM commerce.support_messages WHERE body='蓝牙耳机') FROM schema_migrations`)
	check()
}
