package publicapi

import (
	"strings"
	"testing"
)

// Negative cases added by the independent review of 2026-12-12 where a defense
// existed but no test reached it.

// The namespace comes from the credential: another application's key with the same
// name cannot be changed, removed, emptied or seen.
func TestReviewAppCannotManageAnotherAppsField(t *testing.T) {
	db, app, _, call := testAppAPI(t, "/app-metafields")
	if _, err := db.Exec(t.Context(), `UPDATE external_apps SET metafield_namespace='app_demo';
 WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'other',sha256('other'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://other.example/app','other','{}',sha256('{}'),'app_other','{products.read}',id,sha256('otherfamily'),sha256('otherrefresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id,merchant_editable)
 SELECT 'shop','app_other','note','PrivateNote','single_line_text_field',false,id,true FROM app;
 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 SELECT store_id,'shop',0,'{"app_other":{"note":"private"}}' FROM store_identity`); err != nil {
		t.Fatal(err)
	}
	update := strings.Replace(fieldBody, `"expected_revision":0`, `"expected_revision":1`, 1)
	unset := `{"expected_revision":1,"operations":[{"op":"unset","key":"note"}]}`
	for _, c := range [][3]string{
		{"PUT", "/definitions/shop/note", update},
		{"DELETE", "/definitions/shop/note?expected_revision=1", ""},
		{"PATCH", "/shop/0", unset},
		{"GET", "/definitions", ""},
		{"GET", "/shop/0", ""},
	} {
		w := call(app, c[0], c[1], c[2])
		if strings.Contains(strings.ToLower(w.Body.String()), "private") || c[0] != "GET" && w.Code < 400 {
			t.Fatal(c, w.Code, w.Body)
		}
	}
	// Its own key of the same name is a separate field, and removing it leaves the other alone.
	if w := call(app, "PUT", "/definitions/shop/note", fieldBody); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(app, "DELETE", "/definitions/shop/note?expected_revision=1", ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	var kept bool
	if err := db.QueryRow(t.Context(), `SELECT values_json='{"app_other":{"note":"private"}}' AND d.revision=1 AND f.revision=1 AND f.name='PrivateNote'
 FROM commerce.native_metafield_documents d,commerce.native_field_definitions f`).Scan(&kept); err != nil || !kept {
		t.Fatal(err)
	}
}
