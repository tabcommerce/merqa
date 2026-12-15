package storearchive

import (
	"archive/zip"
	"bytes"
	"io"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/sealedbox"
)

func TestExternalAppsExportRoundTrip(t *testing.T) { restoreApps(t, false, "installed") }

func TestExternalAppsRestoreToNewIdentityUninstalls(t *testing.T) { restoreApps(t, true, "installed") }

func TestAppMetafieldsSurviveExportAndReinstall(t *testing.T) {
	restoreApps(t, false, "retained")
	restoreApps(t, true, "retained")
}
func TestRetainedDataIsReadOnlyAndExported(t *testing.T) {
	restoreApps(t, false, "retained")
	restoreApps(t, false, "expired")
}
func TestOrderFieldsArchiveBothIdentities(t *testing.T) {
	restoreApps(t, false, "order")
	restoreApps(t, true, "order")
}
func restoreApps(t *testing.T, change bool, mode string) {
	ctx := t.Context()
	src, dst := pgtest.PristinePool(t), pgtest.PristinePool(t)
	id := pgtest.Store(t, src)
	key, err := sealedbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SEALING_KEY", key.Encode())
	t.Setenv("PAYMENTS_SEALING_KEY", "")
	if _, err = src.Exec(ctx, `
INSERT INTO users(email,name,password_hash) VALUES ('xa@example.org','test','hash');
INSERT INTO memberships(user_id,role) SELECT id,'owner' FROM users WHERE email='xa@example.org';
INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
VALUES('app',gen_random_uuid(),'demo',sha256('mq_at_example'),'{products.read}',now(),now()+interval '1 hour',now());
INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash,installer_id)
SELECT 'https://example.org/app','demo','{}',sha256('{}'),'app_demo',scopes,id,sha256('family'),sha256('mq_rt_example'),(SELECT id FROM users WHERE email='xa@example.org') FROM integration_tokens WHERE kind='app';
INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id,merchant_editable)
 SELECT 'shop',metafield_namespace,'note','PrivateNote','single_line_text_field',false,id,true FROM external_apps;
INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 SELECT store_id,'shop',0,'{"app_demo":{"note":"private-value"}}' FROM store_identity;
INSERT INTO application_installations(id,creator_id,token_id,name,topics,desired_state,revision,config,created_at,updated_at)
 SELECT gen_random_uuid(),installer_id,token_id,'temporary notice','{app.uninstalled}','paused',1,'temp',now(),now() FROM external_apps;
`); err != nil {
		t.Fatal(err)
	}
	if mode == "order" {
		if _, err = src.Exec(ctx, `INSERT INTO commerce.orders(id) VALUES(7); UPDATE commerce.native_field_definitions SET owner_type='order'; UPDATE commerce.native_metafield_documents SET owner_type='order',owner_id=7`); err != nil {
			t.Fatal(err)
		}
	}
	if mode != "installed" {
		_, err = src.Exec(ctx, `WITH old AS (UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now()-interval '1 day',purge_at=CASE WHEN $1 THEN now() ELSE now()+interval '29 days' END RETURNING token_id) UPDATE integration_tokens SET revoked_at=now() WHERE id IN (SELECT token_id FROM old)`, mode == "expired")
		if err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func(db *pgxpool.Pool) string {
		var s string
		if err := db.QueryRow(ctx, `SELECT jsonb_build_array(a,t)::text FROM external_apps a JOIN integration_tokens t ON t.id=a.token_id`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot(src)
	path := filepath.Join(t.TempDir(), "store.zip")
	if err = Export(ctx, src, id.String(), path, "test", "", []byte(key.Encode())); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(r)
		r.Close()
		if e != nil || mode == "expired" && (bytes.Contains(b, []byte("private-value")) || bytes.Contains(b, []byte("PrivateNote"))) || bytes.Contains(b, []byte("mq_at_example")) || bytes.Contains(b, []byte("mq_rt_example")) {
			t.Fatalf("unsafe member %s: %v", f.Name, e)
		}
	}
	if change {
		id = uuid.New()
	}
	if err = Restore(ctx, dst, id.String(), path, key, key, nil, nil, change); err != nil {
		t.Fatal(err)
	}
	var leaked bool
	if err = dst.QueryRow(ctx, "SELECT EXISTS(SELECT FROM application_installations WHERE topics=ARRAY['app.uninstalled'])").Scan(&leaked); err != nil || leaked {
		t.Fatal("uninstall notice in archive", err)
	}
	if mode == "expired" {
		return
	}
	var intact bool
	if mode == "order" {
		if err = dst.QueryRow(ctx, `SELECT EXISTS(SELECT FROM commerce.native_metafield_documents d JOIN commerce.orders o ON o.id=d.owner_id WHERE d.owner_type='order' AND d.source_id=$1)`, id).Scan(&intact); err != nil || !intact {
			t.Fatal("order owner lost", err)
		}
	}
	if err = dst.QueryRow(ctx, `SELECT d.source_id=$1 AND f.merchant_editable AND a.client_id='https://example.org/app' AND d.values_json->f.namespace->>f.key='private-value' FROM commerce.native_field_definitions f JOIN external_apps a ON a.id=f.external_app_id CROSS JOIN commerce.native_metafield_documents d`, id).Scan(&intact); err != nil || !intact {
		t.Fatal("missing ownership or values", err)
	}
	if !change {
		if snapshot(dst) != before {
			t.Fatal("changed installation")
		}
		return
	}
	var ok bool
	if err = dst.QueryRow(ctx, `SELECT state='uninstalled' AND purge_at=uninstalled_at+interval '30 days' AND revoked_at IS NOT NULL AND refresh_hash IS NULL AND family_hash IS NULL AND previous_refresh_hash IS NULL FROM external_apps a JOIN integration_tokens t ON t.id=a.token_id`).Scan(&ok); err != nil || !ok {
		t.Fatalf("retention: %v", err)
	}
}
