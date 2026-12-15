package externalapps

import (
	"errors"
	"strings"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/externalapp"
	"testing"
	"time"
)

func fieldFixture(t *testing.T) fixture {
	f := setup(t)
	d, e := externalapp.ParseManifest(clientID, []byte(strings.Replace(body(clientID), `"manifest_version":1`, `"manifest_version":1,"handle":"demo"`, 1)), []string{"orders.read"}, false)
	if e != nil {
		t.Fatal(e)
	}
	f.fetch.cache[clientID].doc = d
	f.issue(t, f.grant(t))
	f.exec(t, `INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id,merchant_editable) SELECT 'shop',metafield_namespace,'note','Note','single_line_text_field',false,id,true FROM external_apps`)
	f.exec(t, `INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'shop',0,'{"app_demo":{"note":"secret"},"custom":{"keep":"yes"}}' FROM store_identity`)
	return f
}
func TestNamespaceCannotBeClaimedWhileDataRemains(t *testing.T) {
	f := fieldFixture(t)
	for range 2 {
		_, err := eligibility(t.Context(), sqlc.New(f.db), "https://other.example/app", "app_demo", time.Now())
		if !errors.Is(err, ErrNamespace) {
			t.Fatal(err)
		}
		f.exec(t, `UPDATE external_apps SET state='uninstalled',family_hash=NULL,refresh_hash=NULL,uninstalled_at=now(),purge_at=now()+interval '1 day'; UPDATE integration_tokens SET revoked_at=now() WHERE kind='app'`)
	}
}
func TestReinstallReattachesRetainedData(t *testing.T) {
	f := fieldFixture(t)
	a, _ := sqlc.New(f.db).ExternalAppByClient(t.Context(), clientID)
	if _, err := f.Uninstall(t.Context(), f.owner, a.ID, 1, "retain"); err != nil {
		t.Fatal(err)
	}
	p := f.issue(t, f.grant(t))
	f.check(t, `SELECT external_app_id=$1 AND values_json->namespace->>key='secret' FROM commerce.native_field_definitions,commerce.native_metafield_documents`, p.InstallationID)
}
