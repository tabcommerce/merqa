package dataretention

import (
	"log/slog"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestExpiredAppDataIsPurgedWithinADayWithoutVisits(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{products.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product','app_demo','note','PrivateNote','single_line_text_field',false,id FROM app;

 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 SELECT store_id,'product',n,'{"app_demo":{"note":"hello"}}' FROM store_identity,generate_series(1,1501)n;
 WITH old AS (UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now()-interval '31 days',purge_at=now()-interval '1 hour' RETURNING token_id) UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM old)`); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s := Service{DB: db, Logger: slog.Default(), Now: time.Now}
	s.Run(ctx)
	t.Log("1501 documents in", time.Since(start))
	var done bool
	if err := db.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM external_apps) AND count(*)=1501 AND bool_and(revision=2 AND values_json='{}') FROM commerce.native_metafield_documents`).Scan(&done); err != nil || !done {
		t.Fatal(err)
	}
}
func TestAppDataPurgeAddsNoJobAndNoIdleWrites(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	tx, e := db.Begin(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(t.Context())
	if n, e := sqlc.New(tx).PurgeAppFields(t.Context()); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	var idle bool
	if e := tx.QueryRow(t.Context(), "SELECT pg_current_xact_id_if_assigned() IS NULL").Scan(&idle); e != nil || !idle {
		t.Fatal("unexpected write", e)
	}
}
