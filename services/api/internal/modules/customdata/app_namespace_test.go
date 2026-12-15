package customdata

import (
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	domain "tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/pgtest"
	"testing"
)

func TestAppNamespaceIsReserved(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	store := pgtest.Store(t, db)
	w := Metaobjects{DB: db}
	ns := "app_demo"
	if err := w.createNativeField(t.Context(), store, CDFieldsCreateRequest{OwnerType: "shop", Namespace: &ns, Key: "note", Name: "Note", ValueType: "single_line_text_field", IdempotencyKey: "test"}); err == nil {
		t.Fatal("merchant registered app namespace")
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('shop','app_demo','note','Note','single_line_text_field',false)`); err == nil {
		t.Fatal("missing ownership accepted")
	}
}

func TestAppDefinitionsAreNeverPublic(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{products.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product','app_demo','note','PrivateNote','single_line_text_field',false,id FROM app;
`); err != nil {
		t.Fatal(err)
	}
	for _, setting := range []string{"public_read=true", "filterable=true", "position=1", "namespace='custom'"} {
		if _, err := db.Exec(ctx, "UPDATE commerce.native_field_definitions SET "+setting); err == nil {
			t.Fatal(setting)
		}
	}
	opts, err := sqlc.New(db).ReadDiscoveryOptions(ctx)
	if err != nil || strings.Contains(string(opts.Metafields), "app_demo") {
		t.Fatal(string(opts.Metafields), err)
	}
}
func TestMerchantEditsOnlyEditableAppFields(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	w := Metaobjects{DB: db, Usage: domain.ApplyUsage}
	exec := func(sql string) {
		t.Helper()
		if _, e := db.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	exec(`WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'demo',sha256('demo'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo','{products.read}',id,sha256('family'),sha256('refresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product','app_demo','note','PrivateNote','single_line_text_field',false,id FROM app;
 UPDATE commerce.native_field_definitions SET owner_type='shop'`)
	patch := func(key, revision string) error {
		return w.write(ctx, store, "metafields/patch", []byte(`{"owner_type":"shop","owner_id":"0","expected_schema_revision":"1","expected_revision":"`+revision+`","idempotency_key":"`+key+`","operations":[{"op":"set","namespace":"app_demo","key":"note","value":"hello"}]}`), &CDMetafieldsGetResult{})
	}
	if patch("deny", "0") == nil {
		t.Fatal("read-only field")
	}
	exec("UPDATE commerce.native_field_definitions SET merchant_editable=true")
	if err := patch("allow", "0"); err != nil {
		t.Fatal(err)
	}
	exec(`WITH old AS (UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now(),purge_at=now()+interval '1 day' RETURNING token_id) UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM old)`)
	if patch("retained", "1") == nil {
		t.Fatal("edited after uninstall")
	}
	for _, visible := range []bool{true, false} {
		var doc CDMetafieldsGetResult
		if err := w.read(ctx, store, "metafields/get", map[string]string{"owner_type": "shop", "owner_id": "0"}, &doc); err != nil || (doc.Values["app_demo"] != nil) != visible {
			t.Fatal(err, doc)
		}
		exec("UPDATE external_apps SET purge_at=now()")
	}
}
