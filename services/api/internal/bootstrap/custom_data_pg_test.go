package bootstrap

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

// Both services use their registered HTTP stacks and production database grants.
// The peer fixture deliberately reuses the local definition, field and entry IDs.
func TestAdminMetaobjectsReachEnrolledStorefront(t *testing.T) {
	w := storeFixtureWithPool(t, pgtest.PristinePool(t))
	if err := eventbus.Initialize(t.Context(), w.db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if err := riverqueue.Migrate(t.Context(), w.db, w.sc.Logger); err != nil {
		t.Fatal(err)
	}
	peer := newStoreFixture(t)

	w.sc.DB = roletest.Committed(t, w.db, "../../../../db/roles/api.sql", "p5_cd_admin_")
	w.router = newRouter(w.sc)
	execSQL := func(query string, args ...any) {
		t.Helper()
		if _, err := w.db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, instance := range []*storeFixture{w, peer} {
		if _, err := instance.db.Exec(t.Context(), `INSERT INTO domains(host,kind) VALUES($1,'custom')`, instance.store.String()+".test"); err != nil {
			t.Fatal(err)
		}
	}
	request := func(method, path, body string, status int) map[string]any {
		t.Helper()
		r := w.admin(method, "/api/v1/"+path, body)
		if r.Code != status {
			t.Fatalf("%s %s: %d %s; want %d", method, path, r.Code, r.Body, status)
		}
		var envelope struct{ Data map[string]any }
		if err := json.Unmarshal(r.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	d := request("POST", "metaobject-definitions", `{"idempotency_key":"guide","expected_schema_revision":"0","type":"guide","name":"Guide","storefront_access":"public_read","fields":[{"key":"title","name":"Title","value_type":"single_line_text_field","public":true},{"key":"note","name":"Note","value_type":"single_line_text_field"}]}`, 200)
	if d["schema_revision"] != "1" || len(d["fields"].([]any)) != 2 {
		t.Fatal(d)
	}
	create := fmt.Sprintf(`{"definition_id":%q,"idempotency_key":"new","expected_schema_revision":"1","handle":"guide","operations":[{"op":"set","key":"title","value":"Public guide"},{"op":"set","key":"note","value":"merchant-only"}]}`, d["id"])
	e := request("POST", "metaobjects", create, 200)
	id := e["id"].(string)
	path := "metaobjects/" + id
	if e["revision"] != "1" || e["status"] != "draft" {
		t.Fatal(e)
	}
	// Build the same IDs in the peer database with both fields public.
	peerDefinition := peer.admin("POST", "/api/v1/metaobject-definitions", `{"idempotency_key":"guide","expected_schema_revision":"0","type":"guide","name":"Guide","storefront_access":"public_read","fields":[{"key":"title","name":"Title","value_type":"single_line_text_field","public":true},{"key":"note","name":"Note","value_type":"single_line_text_field","public":true}]}`)
	if peerDefinition.Code != 200 {
		t.Fatal(peerDefinition.Code, peerDefinition.Body)
	}
	peerEntry := peer.admin("POST", "/api/v1/metaobjects", strings.NewReplacer("Public guide", "Peer guide", "merchant-only", "peer-only", `"handle":"guide"`, `"handle":"guide","status":"active"`).Replace(create))
	if peerEntry.Code != 200 {
		t.Fatal(peerEntry.Code, peerEntry.Body)
	}
	readStorefront := func(phase string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", "test", "-trimpath", "tabcommerce.io/storefront/internal/bootstrap/testdata/customdata", "-run", "^TestReadEnrolledMetaobjects$", "-count=1")
		cmd.Env = append(os.Environ(), "CUSTOM_DSN="+w.db.Config().ConnString(), "CUSTOM_PEER_DSN="+peer.db.Config().ConnString(), "CUSTOM_STORE="+w.store.String(), "CUSTOM_PEER="+peer.store.String(), "CUSTOM_PHASE="+phase, "CUSTOM_ENTRY="+id)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("storefront %s: %v\n%s", phase, err, out)
		}
	}
	readStorefront("draft")
	patch := `{"idempotency_key":"publish","expected_schema_revision":"1","expected_revision":"1","status":"active"}`
	if got := request("PATCH", path, patch, 200); got["revision"] != "2" || got["values"].(map[string]any)["note"] != "merchant-only" {
		t.Fatal(got)
	}
	readStorefront("active")
	request("PATCH", path, strings.Replace(patch, "publish", "stale", 1), 409)
	if replay := request("POST", "metaobjects", create, 200); replay["id"] != id || replay["revision"] != "1" || replay["status"] != "draft" {
		t.Fatal("replay not original result", replay)
	}
	if got := request("GET", path, "", 200); got["revision"] != "2" {
		t.Fatal(got)
	}
	if list := request("GET", "metaobject-definitions?first=1", "", 200); len(list["nodes"].([]any)) != 1 {
		t.Fatal(list)
	}
	did := d["id"].(string)
	fieldPath := "metafield-definitions?owner_type=metaobject&owner_definition_id=" + did + "&first=1"
	list := request("GET", fieldPath, "", 200)
	cursor := list["page_info"].(map[string]any)["end_cursor"].(string)
	if list["nodes"].([]any)[0].(map[string]any)["key"] != "title" {
		t.Fatal(list)
	}
	page2 := request("GET", fieldPath+"&after="+cursor, "", 200)
	f := page2["nodes"].([]any)[0].(map[string]any)
	if f["key"] != "note" || request("GET", "metafield-definitions/"+f["id"].(string), "", 200)["public"] != false {
		t.Fatal(page2)
	}
	entryList := "metaobjects?definition_id=" + did + "&status=active&query=gu"
	if l := request("GET", entryList, "", 200); len(l["nodes"].([]any)) != 1 {
		t.Fatal(l)
	}
	request("GET", entryList+"&after="+cursor, "", 422)
	var rows int64
	if err := w.db.QueryRow(t.Context(), `SELECT used_rows FROM commerce.extension_usage WHERE true`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("quota: %d %v", rows, err)
	}
	// An instance has no plan quota: the ledger keeps counting past what a plan used to allow.
	execSQL(`UPDATE commerce.extension_usage SET used_rows=50000 WHERE true`)
	request("POST", "metaobjects", strings.NewReplacer(`"new"`, `"over"`, `"handle":"guide"`, `"handle":"over"`).Replace(create), 200)
	if err := w.db.QueryRow(t.Context(), `SELECT used_rows FROM commerce.extension_usage WHERE true`).Scan(&rows); err != nil || rows != 50001 {
		t.Fatalf("usage after a write past the former quota: %d %v", rows, err)
	}
}
