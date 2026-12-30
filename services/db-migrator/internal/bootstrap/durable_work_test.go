package bootstrap

import "testing"

func TestDurableWorkMigrationRoundTrip(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 92))
	up(t)
	run(t, db, `INSERT INTO commerce.orders(id,source,order_state) VALUES(73,'admin','pending');
 INSERT INTO commerce.exit_archives(request_id,requested_by,state,generation,manifest_sha256,archive_bytes,archive_files,ready_at,expires_at)
 VALUES(gen_random_uuid(),gen_random_uuid(),'ready',gen_random_uuid(),sha256('legacy'),1,1,now(),now()+interval '1 day')`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 93))
	for range 2 {
		up(t)
		holds(t, db, "legacy generation is not attested", `SELECT verified_generation IS NULL AND generation IS NOT NULL AND state='ready' FROM commerce.exit_archives`)
		holds(t, db, "no invented stock", `SELECT NOT commerce.restock_ready(73,gen_random_uuid())`)
		if err := Run([]string{"down", "1"}); err != nil {
			t.Fatal(err)
		}
		holds(t, db, "previous contract", `SELECT to_regprocedure('commerce.restock_ready(bigint,uuid)') IS NULL AND EXISTS(SELECT FROM commerce.orders WHERE id=73 AND order_state='pending')`)
	}
}
