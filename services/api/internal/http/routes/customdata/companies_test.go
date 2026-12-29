package customdata

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/customdata"
	"tabcommerce.io/platform/pgtest"
)

func TestCompanyDirectory(t *testing.T) {
	db := pgtest.IsolatedPool(t)
	ctx, store := t.Context(), pgtest.Store(t, db)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO commerce.customers(id,email,first_name) VALUES(31,'alex@example.test','Alex'),(32,'sam@example.test','Sam')")
	router := chi.NewRouter()
	NewHandler(customdata.New(customdata.Deps{Metaobjects: customdata.Metaobjects{DB: db}})).Register(humachi.New(router, huma.DefaultConfig("test", "1")))
	call := func(query, body string, status int, fields ...string) map[string]any {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/v1/custom-data/companies"+query, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(identity.WithStore(ctx, uuid.New(), store)))
		if w.Code != status {
			t.Fatalf("%s: %d want %d: %s", query, w.Code, status, w.Body)
		}
		for _, field := range fields {
			if !strings.Contains(w.Body.String(), `"field":"`+field+`"`) {
				t.Fatalf("missing %s in %s", field, w.Body)
			}
		}
		var out struct{ Data map[string]any }
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out.Data
	}
	list := func(query string) []any { t.Helper(); return call(query, "", 200)["nodes"].([]any) }
	const create = `{"id":"0","parent":"0","expected_revision":"0","expected_schema_revision":"0","idempotency_key":"create","name":"Books","external_id":"ERP-1","note":"VIP","main_contact_id":"31","initial_location":{"name":"Branch","external_id":"LOC-1","tax_id":"TX","billing_address":{"country":"US","address_1":"12 Main","city":"Chicago","state":"IL","postcode":"60601"},"purchasing":{"buyers":{"32":"admin"},"catalog":"","review":false,"flexible":true,"terms":30,"address":{}}}}`
	const missingZip = `{"country":"US","address_1":"12 Main","city":"Chicago","state":"IL"}`
	call("", strings.Replace(create, `,"postcode":"60601"`, "", 1), 422, "body.initial_location.billing_address.postcode")
	call("", strings.NewReplacer(`"flexible":true`, `"flexible":false`, `"address":{}`, `"address":`+missingZip).Replace(create), 422, "body.initial_location.purchasing.address.postcode")
	if len(list("")) != 0 {
		t.Fatal("created the company despite an unusable address")
	}
	company := call("", create, 200)
	if company["main_contact_name"] != "Alex" || company["location_count"] != float64(1) || company["contact_count"] != float64(2) {
		t.Fatal(company)
	}
	id := company["id"].(string)
	if call("", create, 200)["id"] != id || len(list("?q=alex")) != 1 || len(list("?q=erp-1")) != 1 || len(list("?buyer=31")) != 0 {
		t.Fatal("replay, search or implicit access")
	}
	children := list("?parent=" + id)
	if len(children) != 1 {
		t.Fatal(children)
	}
	branch := children[0].(map[string]any)
	if branch["tax_id"] != "TX" || branch["buyer_emails"].(map[string]any)["32"] != "sam@example.test" || branch["billing_address"].(map[string]any)["city"] != "Chicago" {
		t.Fatal(branch)
	}

	branchID := branch["id"].(string)
	// Even failure in the second insert rolls the entire creation back.
	duplicate := strings.NewReplacer(`"create"`, `"retry"`, "ERP-1", "ERP-2", "LOC-1", "loc-1").Replace(create)
	call("", duplicate, 409, "body.initial_location.external_id")
	call("", strings.Replace(duplicate, "ERP-2", "erp-1", 1), 409, "body.external_id")
	call("", strings.Replace(duplicate, `"32"`, `"999"`, 1), 422)
	call("", strings.Replace(duplicate, `"31"`, `"999"`, 1), 422)
	call("", strings.Replace(duplicate, `"city"`, `"bad_key"`, 1), 422)
	if len(list("")) != 1 {
		t.Fatal("partial creation")
	}
	command := func(key, id, parent, revision, extra string) string {
		return fmt.Sprintf(`{"id":%q,"parent":%q,"expected_revision":%q,"expected_schema_revision":"0","idempotency_key":%q,"name":"Books"%s}`, id, parent, revision, key, extra)
	}
	const fixed = `,"purchasing":{"buyers":{},"catalog":"","review":false,"flexible":false,"terms":0,"address":` + missingZip + `}`
	call("", command("invalid-address", "0", id, "0", fixed), 422, "body.purchasing.address.postcode")
	call("", command("invalid-edit", branchID, id, "1", fixed), 422, "body.purchasing.address.postcode")
	call("", command("invalid-bill", branchID, id, "1", `,"billing_address":`+missingZip), 422, "body.billing_address.postcode")
	call("", command("invalid-state", branchID, id, "1", strings.Replace(fixed, `"IL"`, `"ZZ"`, 1)), 422, "body.purchasing.address.state", "body.purchasing.address.postcode")
	changed := call("", command("edit", id, "0", "1", `,"main_contact_id":"32"`), 200)
	if changed["contact_count"] != float64(1) || changed["note"] != "VIP" || changed["external_id"] != "ERP-1" {
		t.Fatal(changed)
	}
	call("", command("stale", id, "0", "1", `,"note":""`), 409)
	call("", command("move", branchID, "0", "1", ""), 409)
	call("", command("invalid", branchID, id, "1", `,"main_contact_id":"31"`), 422)
	cleared := call("", command("clear", branchID, id, "1", `,"billing_address":{},"tax_id":""`), 200)
	if cleared["billing_address"] != nil || cleared["tax_id"] != nil || cleared["purchasing"] == nil {
		t.Fatal(cleared)
	}
	exec("UPDATE commerce.customers SET email='other@example.test' WHERE id=32")
	if len(list("?buyer=32")) != 0 || list("?id=" + id)[0].(map[string]any)["main_contact_id"] != nil {
		t.Fatal("contact survived identity change")
	}
	if retry := call("", create, 200); retry["main_contact_email"] != nil || retry["contact_count"] != float64(0) {
		t.Fatal("replay exposed an old contact", retry)
	}
	exec(`INSERT INTO commerce.orders(id,order_state,business_purchase) VALUES(90,'checkout-draft',jsonb_build_object('location_id',$1::text))`, branchID)
	remove := command("remove", id, "0", "3", `,"delete":true`)
	call("", remove, 409)
	call("", command("removeBranch", branchID, id, "3", `,"delete":true`), 409)
	if len(list("?parent="+id)) != 1 || len(list("")) != 1 {
		t.Fatal("removed referenced records")
	}
	exec("DELETE FROM commerce.orders WHERE id=90")
	call("", command("staleDelete", id, "0", "2", `,"delete":true`), 409)
	call("", remove, 200)
	call("", remove, 200)
	if len(list("?parent="+id)) != 0 || len(list("")) != 0 {
		t.Fatal("incomplete deletion")
	}
	call("", create, 409)
	var profiles int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.customers WHERE id IN (31,32)").Scan(&profiles); err != nil || profiles != 2 {
		t.Fatal(profiles, err)
	}
	// Older locations might be missing a required postcode. Removing access
	// must still work, but a new grant or any address change needs correction.
	exec(`INSERT INTO commerce.company_records(id,name) VALUES(400,'Old');
 INSERT INTO commerce.company_records(id,parent_id,name,purchasing) VALUES(401,400,'Books','{"buyers":{"31":"ordering"},"terms":0,"flexible":false,"review":false,"address":` + missingZip + `}')`)
	call("", command("replace-legacy", "401", "400", "1", strings.Replace(fixed, `"buyers":{}`, `"buyers":{"32":"ordering"}`, 1)), 422, "body.purchasing.address.postcode")
	call("", command("revoke-legacy", "401", "400", "1", fixed), 200)
	if len(list("?buyer=31")) != 0 {
		t.Fatal("legacy address prevented access removal")
	}
	call("", command("grant-legacy", "401", "400", "2", strings.Replace(fixed, `"buyers":{}`, `"buyers":{"31":"ordering"}`, 1)), 422, "body.purchasing.address.postcode")
	const once = `,"purchasing":{"buyers":{},"catalog":"","review":false,"terms":0,"flexible":true,"address":{"country":"AE","address_1":"1 Main"}}`
	call("", command("emirates", "0", "400", "0", once), 200)
	call("", command("missing-city", "0", "400", "0", strings.Replace(once, "AE", "US", 1)), 422, "body.purchasing.address.city")
}
