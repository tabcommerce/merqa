package orders

import (
	"context"
	"slices"
	"testing"

	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/accounts"
)

func TestCompanyOrderFilters(t *testing.T) {
	s := newSite(t)
	const company = "company_id=9007199254740993"
	const location = "company_location_id=9007199254740995"
	// Matching names and billing fields are deliberately ambiguous. Only the
	// purchase snapshot links an order to its location after a buyer leaves.
	if _, err := s.db.Exec(t.Context(), `
 INSERT INTO commerce.company_records(id,parent_id,name) VALUES
 (9007199254740993,NULL,'Acme'),(9007199254740995,9007199254740993,'North'),
 (11,9007199254740993,'South'),(12,NULL,'Acme'),(13,12,'North');
 INSERT INTO commerce.orders(id,order_state,funds_state,business_purchase,billing_address,tags,created_at)
 SELECT id,status,payment,
 CASE WHEN location IS NULL THEN '{}' ELSE jsonb_build_object('location_id',location,'company','Former name') END,
 '{"company":"Acme"}',ARRAY[tag],timestamptz '2026-01-01' + make_interval(mins=>id)
 FROM (VALUES (21,'processing','paid','9007199254740995','trade'),
              (22,'pending','unpaid','11','trade'),
              (23,'processing','paid','13','trade'),
              (24,'processing','paid',NULL,'trade'),
              (25,'completed','paid','9007199254740995','other'),
              (26,'checkout-draft','unpaid','9007199254740995','trade'),
              (27,'checkout-draft','unpaid','11','trade'),
              (28,'checkout-draft','unpaid','13','trade')) AS facts(id,status,payment,location,tag)`); err != nil {
		t.Fatal(err)
	}
	const orders = "/api/v1/orders?"
	const workspace = "/api/v1/orders/workspace?"
	const drafts = orders + "status=checkout-draft&"
	for _, tc := range []struct {
		path  string
		total int
		ids   []int
	}{
		{workspace + company + "&per_page=2", 3, []int{25, 22}},
		{workspace + company + "&per_page=2&page=2", 3, []int{21}},
		{workspace + company + "&per_page=2&page=3", 3, nil},
		{workspace + location + "&payment=paid&tag=trade", 1, []int{21}},
		{workspace + company + "&company_location_id=13", 0, nil},
		{orders + company + "&status=processing", 1, []int{21}},
		{orders + company + "&" + location, 2, []int{25, 21}},
		{orders + "company_location_id=12", 0, nil},
		{drafts + company + "&per_page=1&page=2", 2, []int{26}},
		{drafts + location + "&q=26", 1, []int{26}},
		{drafts + company + "&q=28", 0, nil},
	} {
		data := s.want(s.call(staff(s.store, "orders.read", "customers.read"), "GET", tc.path, ""), 200, "").data()
		nodes, total := data["items"], data["total"]
		if page, ok := data["page_info"].(map[string]any); ok {
			nodes, total = data["nodes"], page["total_count"]
		}
		var ids []int
		for _, node := range nodes.([]any) {
			ids = append(ids, int(node.(map[string]any)["id"].(float64)))
		}
		if total != float64(tc.total) || !slices.Equal(ids, tc.ids) {
			t.Fatalf("%s: total %v, IDs %v, want %d and %v", tc.path, total, ids, tc.total, tc.ids)
		}
	}
	support := func(ctx context.Context) context.Context {
		return identity.WithAccess(ctx, accounts.Access{Role: "support", StoreID: s.store, Permissions: []string{"orders.read", "customers.read"}})
	}
	for _, path := range []string{workspace, drafts} {
		s.want(s.call(staff(s.store, "orders.read"), "GET", path+"q=21", ""), 200, "")
		s.want(s.call(staff(s.store, "orders.read"), "GET", path+company, ""), 403, "permission_required")
		s.want(s.call(staff(s.store, "customers.read"), "GET", path+location, ""), 403, "permission_required")
		s.want(s.call(support, "GET", path+company, ""), 403, "support_forbidden")
		for _, invalid := range []string{"company_id=0", "company_id=01", "company_location_id=-1", "company_location_id=9223372036854775808", "company_id=", "company_id=1&company_id=2"} {
			s.want(s.call(s.owner, "GET", path+invalid, ""), 422, "")
		}
	}
}
