package main

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/storeidentity"
)

func TestStoreMaintenance(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	t.Setenv("POSTGRES_DSN", db.Config().ConnString())
	t.Setenv("MERQA_STORE_ID", "")
	old, newID := uuid.New(), uuid.New()
	run := func(code int, args ...string) {
		t.Helper()
		err := runStore(ctx, args)
		if exitCode(err) != code {
			t.Fatalf("%v: %v, want status %d", args, err, code)
		}
	}
	run(2, "init", "--id", "invalid")
	run(3, "rekey", "--new-id", newID.String())
	run(0, "init", "--id", old.String(), "--name", "Merchant")
	run(1, "init", "--id", newID.String())
	_, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,source) VALUES(42,encode(sha256(convert_to('native:'||$1::text,'UTF8')),'hex'))`, old.String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed,checkout_selection)
 VALUES('stripe','test',2,encode(sha256(convert_to('native:'||$1::text,'UTF8')),'hex'),'merchant','abcd','selected')`, old.String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO public.store_payment_connections(provider,live,generation,status,provider_account_id,charges_enabled,bound_at)
 VALUES('stripe',false,2,'connected','merchant',true,now())`)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"INSERT INTO commerce.storefront_redirect_versions(source_id) VALUES($1)",
		"INSERT INTO commerce.storefront_redirects(source_id,id,source_path,target,kind,resource_id) VALUES($1,1,'/old/','/new/','manual',0)",
	} {
		if _, err := db.Exec(ctx, query, old); err != nil {
			t.Fatal(err)
		}
	}
	owner, client, hook := uuid.New(), uuid.New(), uuid.New()
	for _, seed := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users(id,email,name,password_hash) VALUES($1,'owner@example.test','Owner','test')`, []any{owner}},
		{`INSERT INTO integration_tokens(id,user_id,name,scopes,token_hash,created_at,expires_at,quota_window) VALUES($1,$2,'ERP','{products.read}',sha256($1::uuid::text::bytea),now(),now()+interval '1 day',now())`, []any{client, owner}},
		{`INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at) VALUES($1,$2,$3,'ERP','{product.changed}','active',1,'sealed',now(),now())`, []any{hook, owner, client}},
		{`INSERT INTO app_event_deliveries(event_id,revision,topic,state,deadline_at,application_id,body) SELECT gen_random_uuid(),1,'product.changed',s,now()+interval '1 hour',$1,'{}' FROM unnest(ARRAY['pending','accepted']) AS s`, []any{hook}},
	} {
		if _, err := db.Exec(ctx, seed.sql, seed.args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MERQA_STORE_ID", uuid.NewString())
	run(3, "rekey", "--new-id", newID.String())
	t.Setenv("MERQA_STORE_ID", old.String())
	if _, err := db.Exec(ctx, `INSERT INTO commerce.media_files(storage_key) VALUES('media/'||$1::text||'/live.png')`, old.String()); err != nil {
		t.Fatal(err)
	}
	run(0, "rekey", "--new-id", newID.String())
	var key string
	if err := db.QueryRow(ctx, "SELECT storage_key FROM commerce.media_files").Scan(&key); err != nil || key != "media/"+newID.String()+"/live.png" {
		t.Fatalf("rekeyed media key: %s %v", key, err)
	}
	if _, err := storeidentity.Load(ctx, db, newID.String()); err != nil {
		t.Fatal(err)
	}
	var ok bool
	err = db.QueryRow(ctx, `SELECT name='Merchant' AND source=encode(sha256(convert_to($1,'UTF8')),'hex') FROM public.stores CROSS JOIN commerce.orders WHERE id=42`, fmt.Sprintf("native:%s", newID)).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("rekeyed rows: %v %v", ok, err)
	}
	err = db.QueryRow(ctx, `SELECT g.ended='owner_revoked' AND g.sealed IS NULL AND g.checkout_selection='disabled'
 AND c.status='disconnected' AND c.provider_account_id IS NULL AND c.generation=2
 FROM commerce.payment_grants g JOIN public.store_payment_connections c USING(provider)`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("old payment registration remains: %v %v", ok, err)
	}
	err = db.QueryRow(ctx, `SELECT target='/new/' FROM commerce.storefront_redirects JOIN commerce.storefront_redirect_versions USING(source_id) WHERE source_id=$1`, newID).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("redirect under replacement identity: %v %v", ok, err)
	}
	var retained int
	err = db.QueryRow(ctx, `SELECT count(*) FROM public.app_event_deliveries d JOIN public.application_installations h ON h.id=d.application_id JOIN public.integration_tokens t ON t.id=h.token_id
 WHERE t.revoked_at IS NOT NULL AND h.config IS NULL AND h.desired_state='removed' AND (d.state='accepted' OR (d.state='cancelled' AND d.reason='grant_changed'))`).Scan(&retained)
	if err != nil || retained != 2 {
		t.Fatalf("webhook history after rekey: %d rows: %v", retained, err)
	}
}

func TestRekeyUpdatesNativeCheckoutBinding(t *testing.T) {
	ctx := t.Context()
	db := pgtest.PristinePool(t)
	old, next, checkout := uuid.New(), uuid.New(), uuid.New()
	if err := storeidentity.Init(ctx, db, old, "Shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,checkout_id,order_state,funds_state) VALUES(81,$1,'pending','unpaid')`, checkout); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO commerce.checkout_attempts(checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation)
 VALUES($1,1,1,'original',1,'{}','{}',gen_random_uuid(),now(),'stripe','test','fixture',1)`, checkout.String()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MERQA_STORE_ID", old.String())
	if err := moveStore(ctx, db, next, nil); err != nil {
		t.Fatal(err)
	}
	var binding uuid.UUID
	if err := db.QueryRow(ctx, "SELECT origin_installation FROM commerce.checkout_attempts").Scan(&binding); err != nil || binding != next {
		t.Fatalf("native checkout origin %s: %v", binding, err)
	}
}
