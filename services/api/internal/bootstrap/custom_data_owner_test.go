package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"tabcommerce.io/platform/pgtest"
)

func TestNativeMetafieldsKeepTheirStoreIdentity(t *testing.T) {
	w := storeFixtureWithPool(t, pgtest.PristinePool(t))
	peer := newStoreFixture(t)

	w.router = newRouter(w.sc)
	if _, err := w.db.Exec(t.Context(), `INSERT INTO commerce.content_entries(id,kind,title,slug,status) VALUES(17,'page','Guide','guide','publish')`); err != nil {
		t.Fatal(err)
	}
	field := `{"idempotency_key":"link","expected_schema_revision":"0","owner_type":"shop","namespace":"custom","key":"guide","name":"Guide","value_type":"page_reference"}`
	path := "/api/v1/metafields/shop/0"
	for _, instance := range []*storeFixture{w, peer} {
		res := instance.admin("POST", "/api/v1/metafield-definitions", field)
		if res.Code != 200 {
			t.Fatalf("field: %d %s", res.Code, res.Body)
		}
	}
	command := `{"idempotency_key":"set","expected_revision":"0","expected_schema_revision":"1","operations":[{"op":"set","namespace":"custom","key":"guide","value":{"kind":"page","id":"17"}}]}`
	if res := peer.admin("PATCH", path, command); res.Code != 422 {
		t.Fatalf("cross-store target accepted: %d %s", res.Code, res.Body)
	}
	if res := w.admin("PATCH", path, command); res.Code != 200 || !strings.Contains(res.Body.String(), `"revision":"1"`) {
		t.Fatalf("save: %d %s", res.Code, res.Body)
	}
	res := w.admin("GET", path, "")
	var out struct {
		Data struct {
			Revision string
			Values   map[string]any
		}
	}
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.Data.Revision != "1" || len(out.Data.Values) != 1 {
		t.Fatalf("replacement inherited document: %d %s", res.Code, res.Body)
	}
	if res = w.admin("PATCH", path, command); res.Code != 200 {
		t.Fatalf("old receipt rebound: %d %s", res.Code, res.Body)
	}
}
