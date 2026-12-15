package customdata

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/api/internal/modules/integrations"
	domain "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/pgtest"
)

// Negative cases added by the independent review of 2026-12-12 where a defense
// existed but no test reached it.

// A request admitted before an uninstall, a scope reduction or a revocation
// commits nothing and reads nothing afterwards.
func TestReviewEarlierAdmissionLosesFieldsWithItsGrant(t *testing.T) {
	const uninstall = `WITH old AS (UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now(),purge_at=now()+interval '1 day' RETURNING token_id) UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM old)`
	for name, change := range map[string]string{
		"uninstalled": uninstall,
		"reduced":     `UPDATE external_apps SET scopes='{products.read}'`,
		"revoked":     `WITH old AS (UPDATE external_apps SET credential_state='reauthorization_required',family_hash=NULL,refresh_hash=NULL RETURNING token_id) UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM old)`,
	} {
		t.Run(name, func(t *testing.T) {
			db := pgtest.IsolatedPool(t)
			ctx := t.Context()
			a := integrations.Admission{Credential: integrations.Credential{ID: uuid.New(), StoreID: pgtest.Store(t, db), Scopes: []string{"orders.read"}}}
			var installation uuid.UUID
			if err := db.QueryRow(ctx, `WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',$1,'demo',sha256('demo'),'{orders.read}',now(),now()+interval '1 hour',now()) RETURNING id)
 INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{orders.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id`, a.ID).Scan(&installation); err != nil {
				t.Fatal(err)
			}
			a.InstallationID = &installation
			exec := func(sql string) {
				t.Helper()
				if _, err := db.Exec(ctx, sql); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO commerce.orders(id) VALUES(7)`)
			s := New(Deps{Metaobjects: Metaobjects{DB: db, Usage: domain.ApplyUsage}})
			if _, err := s.SetAppField(ctx, a, "order", "note", AppFieldInput{Name: "Note", ValueType: "single_line_text_field"}, false); err != nil {
				t.Fatal(err)
			}
			set := func(revision string) *CDMetafieldsPatchRequest {
				return &CDMetafieldsPatchRequest{ExpectedRevision: revision, Operations: []CDOperation{{Op: "set", Key: "note", Value: json.RawMessage(`"private"`)}}}
			}
			if v, err := s.AppDocument(ctx, a, "order", 7, set("0")); err != nil || len(v.Values) != 1 {
				t.Fatal(v, err)
			}
			exec(change)
			for _, patch := range []*CDMetafieldsPatchRequest{nil, set("1")} {
				if v, err := s.AppDocument(ctx, a, "order", 7, patch); !errors.Is(err, integrations.ErrScope) || len(v.Values) != 0 {
					t.Fatal(v, err)
				}
			}
			var kept bool
			if err := db.QueryRow(ctx, `SELECT revision=1 FROM commerce.native_metafield_documents`).Scan(&kept); err != nil || !kept {
				t.Fatal("written", err)
			}
		})
	}
}

// The functions that erase with the owner's rights are closed to every role without
// an explicit grant, and objects of the calling session do not redirect them.
func TestReviewErasureFunctionsRunOnTheStoresOwnTables(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	var closed int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace AND n.nspname='commerce'
 WHERE p.proname IN ('purge_app_fields','erase_guest_order_fields','erase_customer_order_fields','remove_customer_order_fields','delete_owner_metafields')
 AND p.prosecdef AND p.proconfig[1] LIKE 'search_path=pg_catalog%' AND p.prosrc !~* '\mexecute\M'
 AND (p.prorettype='trigger'::regtype OR NOT has_function_privilege('public',p.oid,'EXECUTE'))`).Scan(&closed); err != nil || closed != 5 {
		t.Fatal(closed, err)
	}
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, `INSERT INTO commerce.orders(id,customer_id) VALUES(7,9);
 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'order',7,'{"custom":{"note":"keep"}}' FROM store_identity;
 INSERT INTO commerce.extension_usage(used_rows,used_bytes) SELECT 1,commerce.custom_values_bytes(values_json) FROM commerce.native_metafield_documents;
 CREATE TEMP TABLE store_identity(store_id uuid); INSERT INTO pg_temp.store_identity VALUES('00000000-0000-0000-0000-000000000001');
 CREATE TEMP TABLE orders AS SELECT 7::bigint AS id,1::bigint AS customer_id;
 CREATE TEMP TABLE external_apps(LIKE public.external_apps);
 SET search_path=pg_temp,public`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		store    uuid.UUID
		customer int64
		left     int
	}{{uuid.MustParse("00000000-0000-0000-0000-000000000001"), 9, 1}, {store, 1, 1}, {store, 0, 1}, {store, 9, 0}} {
		if _, err = conn.Exec(ctx, `SELECT commerce.erase_customer_order_fields($1,$2)`, c.store, c.customer); err != nil {
			t.Fatal(err)
		}
		var left int
		if err = conn.QueryRow(ctx, `SELECT count(*) FROM commerce.native_metafield_documents`).Scan(&left); err != nil || left != c.left {
			t.Fatal(c, left, err)
		}
	}
	if _, err = conn.Exec(ctx, "DISCARD ALL"); err != nil {
		t.Fatal(err)
	}
}

// The owner may change the values an app opens for editing, not the app's definition.
// The owner's own receipts keep no copy of app values, which would outlive a purge.
func TestReviewOwnerLeavesAppDefinitionsAndKeepsNoCopy(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	var field int64
	if err := db.QueryRow(ctx, `WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{products.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id),
 product AS (INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (9,'Mug','mug','simple','active')),
 own AS (INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('product','custom','own','Own','single_line_text_field',false)),
 doc AS (INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'product',9,'{"app_demo":{"note":"private"}}' FROM store_identity)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id,merchant_editable)
 SELECT 'product','app_demo','note','Note','single_line_text_field',false,id,true FROM app RETURNING id`).Scan(&field); err != nil {
		t.Fatal(err)
	}
	w := Metaobjects{DB: db, Usage: domain.ApplyUsage, CursorRoot: "test"}
	if err := w.deleteProductField(ctx, store, field, 1, "delete"); !errors.Is(err, ErrEditConflict) {
		t.Fatal("owner deleted an app definition", err)
	}
	yes := true
	if err := w.updateNativeFieldSettings(ctx, store, field, CDFieldsUpdateRequest{ExpectedRevision: "1", Public: &yes, IdempotencyKey: "publish"}, false); err == nil {
		t.Fatal("owner published an app definition")
	}
	var out CDMetafieldsGetResult
	if err := w.write(ctx, store, "metafields/patch", []byte(`{"owner_type":"product","owner_id":"9","expected_schema_revision":"2","expected_revision":"1","idempotency_key":"edit","operations":[{"op":"set","namespace":"custom","key":"own","value":"mine"}]}`), &out); err != nil || out.Values["app_demo"] == nil {
		t.Fatal(out, err)
	}
	var clean bool
	if err := db.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(result_json::text LIKE '%mine%' AND result_json::text NOT LIKE '%private%')
 AND (SELECT count(*)=1 FROM commerce.native_field_definitions WHERE id=$1 AND revision=1 AND NOT public_read) FROM commerce.custom_data_commands`, field).Scan(&clean); err != nil || !clean {
		t.Fatal("receipt or definition", err)
	}
}
