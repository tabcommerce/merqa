package publicapi

import (
	"strings"
	"testing"
)

// XS-06 of docs/plan/2026-12-12-external-apps-landed-security-review.md: this fails until a
// reference cannot tell an application about a resource that its scopes do not let it read.
func TestReviewReferencesDoNotRevealUnreadableResources(t *testing.T) {
	db, app, _, call := testAppAPI(t, "/app-metafields")
	if _, err := db.Exec(t.Context(), `UPDATE external_apps SET metafield_namespace='app_demo',scopes='{orders.read}';
 UPDATE integration_tokens SET scopes='{orders.read}' WHERE kind='app';
 INSERT INTO commerce.products(id,title,slug,product_kind,status) VALUES (9,'Unannounced','unannounced','simple','draft')`); err != nil {
		t.Fatal(err)
	}
	if w := call(app, "GET", "/product/9", ""); w.Code != 403 {
		t.Fatal("the application reads products", w.Code)
	}
	field := strings.Replace(fieldBody, "single_line_text_field", "product_reference", 1)
	if w := call(app, "PUT", "/definitions/shop/probe", field); w.Code != 200 {
		return // Refusing the definition closes the probe too.
	}
	probe := func(id string) int {
		return call(app, "PATCH", "/shop/0", `{"expected_revision":0,"operations":[{"op":"set","key":"probe","value":{"kind":"product","id":"`+id+`"}}]}`).Code
	}
	if missing, draft := probe("10"), probe("9"); missing != draft || missing != 403 {
		t.Fatalf("missing product: %d, draft product: %d", missing, draft)
	}
}
