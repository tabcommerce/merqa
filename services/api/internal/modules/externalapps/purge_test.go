package externalapps

import (
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	"testing"
)

func TestDeleteNowHidesThenPurges(t *testing.T) {
	f := fieldFixture(t)
	a, _ := sqlc.New(f.db).ExternalAppByClient(t.Context(), clientID)
	if _, err := f.Uninstall(t.Context(), f.owner, a.ID, 1, "delete"); err != nil {
		t.Fatal(err)
	}
	f.check(t, `SELECT NOT EXISTS(SELECT FROM external_apps) AND NOT EXISTS(SELECT FROM commerce.native_field_definitions)
 AND values_json='{"custom":{"keep":"yes"}}' AND revision=2 FROM commerce.native_metafield_documents`)
}
func TestPurgeResumesAfterInterruption(t *testing.T) {
	f := fieldFixture(t)
	f.exec(t, `INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json) SELECT store_id,'customer',n,'{"app_demo":{"note":"secret"}}' FROM store_identity,generate_series(1,500)n`)
	a, _ := sqlc.New(f.db).ExternalAppByClient(t.Context(), clientID)
	if _, err := f.Uninstall(t.Context(), f.owner, a.ID, 1, "delete"); err != nil {
		t.Fatal(err)
	}
	f.check(t, `SELECT count(*)=1 AND EXISTS(SELECT FROM external_apps WHERE metafield_namespace='app_demo') FROM commerce.native_metafield_documents WHERE values_json ? 'app_demo'`)
	f.PurgeDue(t.Context())
	f.check(t, `SELECT NOT EXISTS(SELECT FROM external_apps) AND NOT EXISTS(SELECT FROM commerce.native_metafield_documents WHERE values_json ? 'app_demo')`)
}
