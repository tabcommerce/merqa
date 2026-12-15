package publicapi

import (
	"fmt"
	"strings"
	"testing"
)

const fieldBody = `{"expected_revision":0,"name":"Note","value_type":"single_line_text_field","is_list":false,"merchant_editable":false}`
const setNote = `{"expected_revision":0,"operations":[{"op":"set","key":"note","value":"hello"}]}`

func TestAppMetafieldsAreConfinedToTheNamespace(t *testing.T) {
	db, app, owner, call := testAppAPI(t, "/app-metafields")
	if _, e := db.Exec(t.Context(), `UPDATE external_apps SET metafield_namespace='app_demo'; INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list) VALUES('shop','custom','note','Private','single_line_text_field',false)`); e != nil {
		t.Fatal(e)
	}
	def := "/definitions/shop/note"
	check := func(token, m, p, b string, code int) string {
		t.Helper()
		w := call(token, m, p, b)
		if w.Code != code {
			t.Fatalf("%s %s: %d %s", m, p, w.Code, w.Body)
		}
		return w.Body.String()
	}
	check(owner, "PUT", def, fieldBody, 403)
	check(app, "PUT", def, fieldBody, 200)
	check(app, "PUT", def, fieldBody, 409)
	check(app, "PATCH", "/shop/0", strings.Replace(setNote, `"key"`, `"namespace":"custom","key"`, 1), 422)
	for _, bad := range []string{`\ud800`, `\udc00`, `\ud800X`} {
		check(app, "PATCH", "/shop/0", strings.Replace(setNote, "hello", bad, 1), 422)
	}
	check(app, "PATCH", "/shop/0", setNote, 200)
	check(app, "PATCH", "/shop/0", setNote, 409)
	if !strings.Contains(check(app, "GET", "/shop/0", "", 200), "hello") || strings.Contains(check(app, "GET", "/definitions", "", 200), "Private") {
		t.Fatal("wrong namespace")
	}
	check(app, "DELETE", def+"?expected_revision=1", "", 200)
	if strings.Contains(check(app, "GET", "/shop/0", "", 200), "hello") {
		t.Fatal("value survived deletion")
	}
}
func TestAppMetafieldsNeedResourceReadScope(t *testing.T) {
	db, app, _, call := testAppAPI(t, "/app-metafields")
	if _, e := db.Exec(t.Context(), "UPDATE external_apps SET metafield_namespace='app_demo'"); e != nil {
		t.Fatal(e)
	}
	for path, code := range map[string]int{"/customer/1": 403, "/page/1": 403, "/article/1": 403, "/product/99999": 404, "/variant/99999": 404} {
		for m, b := range map[string]string{"GET": "", "PATCH": setNote} {
			w := call(app, m, path, b)
			if w.Code != code {
				t.Fatalf("%s %s: %d %s", m, path, w.Code, w.Body)
			}
		}
	}
}

func TestAppFieldLimitsAndOtherNamespace(t *testing.T) {
	db, app, _, call := testAppAPI(t, "/app-metafields")
	if _, err := db.Exec(t.Context(), `UPDATE external_apps SET metafield_namespace='app_demo';
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product',metafield_namespace,'field'||n,'Note','single_line_text_field',true,id FROM external_apps,generate_series(1,50)n;
 INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (9,'Mug','mug','simple','active');
 WITH token AS (INSERT INTO integration_tokens(kind,id,name,token_hash,scopes,created_at,expires_at,quota_window)
 VALUES('app',gen_random_uuid(),'other',sha256('other'),'{products.read}',now(),now()+interval '1 hour',now()) RETURNING id),
 app AS (INSERT INTO external_apps(client_id,name,metadata,manifest_digest,metafield_namespace,scopes,token_id,family_hash,refresh_hash)
 SELECT 'https://other.example/app','other','{}',sha256('{}'),'app_other','{products.read}',id,sha256('otherfamily'),sha256('otherrefresh') FROM token RETURNING id)
 INSERT INTO commerce.native_field_definitions(owner_type,namespace,key,name,value_type,is_list,external_app_id)
 SELECT 'product','app_other','note','PrivateNote','single_line_text_field',false,id FROM app;
 INSERT INTO commerce.native_metafield_documents(source_id,owner_type,owner_id,values_json)
 SELECT store_id,'product',9,'{"app_other":{"note":"private"}}' FROM store_identity`); err != nil {
		t.Fatal(err)
	}
	if w := call(app, "PUT", "/definitions/shop/extra", fieldBody); w.Code != 422 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(app, "GET", "/product/9", ""); w.Code != 200 || strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(app, "PATCH", "/product/9", strings.Replace(setNote, "revision\":0", "revision\":1", 1)); w.Code != 422 {
		t.Fatal(w.Code, w.Body)
	}
	values := make([]string, 85)
	for i := range values {
		values[i] = fmt.Sprintf(`"%03d%s"`, i, strings.Repeat("x", 207))
	}
	patch := func(n int) string {
		list := strings.Join(values[:n], ",")
		return `{"expected_revision":1,"operations":[{"op":"set","key":"field1","value":[` + list + `]},{"op":"set","key":"field2","value":[` + list + `]}]}`
	}
	if w := call(app, "PATCH", "/product/9", patch(85)); w.Code != 422 {
		t.Fatal(w.Code)
	}
	if w := call(app, "PATCH", "/product/9", patch(2)); w.Code != 200 || strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Code, w.Body)
	}
	var kept bool
	if err := db.QueryRow(t.Context(), `SELECT values_json->'app_other'->>'note'='private' FROM commerce.native_metafield_documents`).Scan(&kept); err != nil || !kept {
		t.Fatal(err)
	}
}

func TestAppOrderMetafieldsScope(t *testing.T) {
	db, app, _, call := testAppAPI(t, "/app-metafields")
	ctx := t.Context()
	if _, err := db.Exec(ctx, `UPDATE external_apps SET metafield_namespace='app_demo';INSERT INTO commerce.orders(id) VALUES(7)`); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"PATCH", "GET"} {
		if w := call(app, m, "/order/7", setNote); w.Code != 403 {
			t.Fatal(w.Code, w.Body)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE external_apps SET scopes='{orders.read}';UPDATE integration_tokens SET scopes='{orders.read}' WHERE kind='app'`); err != nil {
		t.Fatal(err)
	}
	if w := call(app, "GET", "/order/88", ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(app, "PUT", "/definitions/order/note", fieldBody); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(app, "PATCH", "/order/7", setNote); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(app, "GET", "/order/7", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "hello") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestAppReferenceListsRequireTargetAccess(t *testing.T) {
	db, app, _, call := testAppAPI(t, "/app-metafields")
	if _, err := db.Exec(t.Context(), `UPDATE external_apps SET metafield_namespace='app_demo';
 INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES(9,'Draft','draft','simple','draft')`); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"page", "article", "product"} {
		field := strings.Replace(strings.Replace(fieldBody, "single_line_text_field", kind+"_reference", 1), `"is_list":false`, `"is_list":true`, 1)
		if w := call(app, "PUT", "/definitions/shop/probe_"+kind, field); w.Code != 200 {
			t.Fatal(kind, w.Code, w.Body)
		}
		patch := fmt.Sprintf(`{"expected_revision":0,"operations":[{"op":"set","key":"probe_%s","value":[{"kind":"%s","id":"9"}]}]}`, kind, kind)
		want := 403
		if kind == "product" {
			want = 200
		}
		if w := call(app, "PATCH", "/shop/0", patch); w.Code != want {
			t.Fatal(kind, w.Code, w.Body)
		}
	}
}
