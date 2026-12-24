package publicapi_test

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/forms"
	"tabcommerce.io/api/internal/modules/integrations"
	"tabcommerce.io/api/internal/modules/orders"
)

func TestMCPOperationsCatalog(t *testing.T) {
	h := newPublicHarness(t, nil)
	byScope := map[string]string{
		"products.read":           "list_products get_product list_variations",
		"inventory.read":          "list_inventory",
		"orders.read":             "list_orders get_order list_order_queue get_packing_slips get_sales_report list_order_notes list_order_refunds list_order_discount_allocations",
		"customers.read":          "list_customers search_customers get_customer",
		"collections.read":        "list_collections get_collection list_product_collections",
		"discounts.read":          "list_discounts get_discount get_discount_rule get_discount_preview list_discount_codes",
		"markets.read":            "list_markets",
		"products.write":          "create_product_draft update_product set_product_publication create_variation update_variations",
		"collections.write":       "create_hidden_collection update_collection set_collection_membership",
		"discounts.write":         "create_discount_draft update_discount_rule issue_discount_code rename_discount_code archive_discount_code",
		"inventory.write":         "set_inventory set_stock_state",
		"customers.write":         "update_customer_tags",
		"orders.write":            "add_order_note set_order_status",
		"shipments.write":         "create_shipment undo_shipment",
		"support.read":            "list_pending_support search_support_conversations get_support_conversation support_metrics support_activity get_support_file filter_support_conversations get_support_record support_report",
		"support.reply":           "manage_support_conversation update_support_record",
		"forms.read":              "list_forms list_form_submissions",
		"purchase_contracts.read": "get_purchase_contract",
		"subscriptions.read":      "get_subscription",
		"recoveries.read":         "list_recoveries get_recovery",
		"recoveries.write":        "issue_recovery_link manage_recovery",
		"reviews.read":            "list_reviews get_review_media",
		"reviews.write":           "moderate_review",
		"reviews.settings":        "get_review_settings update_review_settings list_review_invitations send_review_invitation",
	}
	key, id := h.credential(integrations.OwnerScopes...)
	revision := int64(1)
	for _, scope := range integrations.OwnerScopes {
		want := strings.Fields("get_identity get_shop " + byScope[scope])
		if len(want) == 2 {
			t.Fatalf("untested scope %s", scope)
		}
		current, err := h.tokens.Update(t.Context(), h.user, h.store, id, integrations.UpdateRequest{ExpectedRevision: revision, Name: "Scope check", Scopes: []string{scope}})
		if err != nil {
			t.Fatal(err)
		}
		revision = current.Revision
		var list struct {
			Result struct {
				Tools []struct {
					Name        string
					InputSchema json.RawMessage
				}
			}
		}
		if err := json.Unmarshal(h.rpc(key, discover).Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range list.Result.Tools {
			if strings.Contains(string(tool.InputSchema), `"$ref"`) {
				t.Fatal("unresolved schema", tool.Name)
			}
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		slices.Sort(want)
		if !slices.Equal(names, want) {
			t.Fatalf("%s tools %v, want %v", scope, names, want)
		}
	}
	// Direct calls with stale tool lists must be denied before parameter validation.
	limited := h.token("markets.read")
	for scope, names := range byScope {
		if scope == "markets.read" {
			continue
		}
		for _, name := range strings.Fields(names) {
			if w := h.rpc(limited, invoke(name, "{}")); w.Code != 403 {
				t.Errorf("%s must reject before validation: %d", name, w.Code)
			}
		}
	}
}

type snapshot struct {
	ID       int64
	Version  string
	Revision int32
}

func readSnapshot(t *testing.T, s string) snapshot {
	t.Helper()
	var out struct{ Data snapshot }
	if err := json.Unmarshal([]byte(s), &out); err != nil || out.Data.ID == 0 {
		t.Fatalf("snapshot: %s %v", s, err)
	}
	return out.Data
}

func TestMCPCatalogLifecycle(t *testing.T) {
	h := newPublicHarness(t, nil)
	key := h.token("products.read", "products.write")
	id := readSnapshot(t, h.tool(key, "create_product_draft", `{"name":"Lamp","idempotency_key":"catalog-draft-1234"}`, true)).ID
	read := func() snapshot {
		return readSnapshot(t, h.tool(key, "get_product", fmt.Sprintf(`{"product_id":%d}`, id), true))
	}
	old := read()
	if old.Version == "" {
		t.Fatal("no version for product")
	}
	edit := fmt.Sprintf(`{"product_id":%d,"expected_version":%q,"name":"New Lamp","vendor":"Light","tags":["new"],"regular_price":"39.90","sale_price":"29.90","featured":true}`, id, old.Version)
	if !strings.Contains(h.tool(key, "update_product", edit, true), "New Lamp") {
		t.Fatal("missing update")
	}
	h.tool(key, "update_product", strings.Replace(edit, "New Lamp", "Stale", 1), false)
	// Two agents saw the same product. The catalog lock must admit one edit.
	current := read()
	results := make(chan string, 2)
	for _, title := range []string{"First", "Second"} {
		body := invoke("update_product", fmt.Sprintf(`{"product_id":%d,"expected_version":%q,"name":%q}`, id, current.Version, title))
		go func() {
			var response string
			defer func() { results <- response }()
			response = h.rpc(key, body).Body.String()
		}()
	}
	a, b := <-results, <-results
	if strings.Count(a+b, `"structuredContent"`) != 1 || strings.Count(a+b, "(409)") != 1 {
		t.Fatalf("concurrent edits: %s %s", a, b)
	}
	for _, status := range []string{"active", "archived", "draft"} {
		cmd := fmt.Sprintf(`{"product_id":%d,"expected_version":%q,"status":%q,"online_store":true}`, id, read().Version, status)
		result := h.tool(key, "set_product_publication", cmd, true)
		if !strings.Contains(result, `"status":"`+status+`"`) {
			t.Fatal(result)
		}
	}
}

func TestMCPVariantsAndInventory(t *testing.T) {
	h := newPublicHarness(t, nil)
	k := h.token("products.read", "products.write", "inventory.read", "inventory.write")
	draft := `{"idempotency_key":"variable-draft-123","name":"Shirt","options":[{"name":"Size","values":[{"name":"S"},{"name":"M"}]}]}`
	h.tool(k, "create_product_draft", strings.Replace(draft, `"name":"S"`, `"name":"S","status":"publish"`, 1), false)
	id := readSnapshot(t, h.tool(k, "create_product_draft", draft, true)).ID
	read := fmt.Sprintf(`{"product_id":%d}`, id)
	snap := readSnapshot(t, h.tool(k, "get_product", read, true))
	create := fmt.Sprintf(`{"product_id":%d,"expected_version":%q,"idempotency_key":"shirt-small-12345","selected_options":[{"name":"Size","value":"S"}],"sku":"SH-S","regular_price":"15"}`, id, snap.Version)
	first := h.tool(k, "create_variation", create, true)
	if h.tool(k, "create_variation", create, true) != first {
		t.Fatal("duplicate variant")
	}
	vid := readSnapshot(t, first).ID
	h.tool(k, "update_product", fmt.Sprintf(`{"product_id":%d,"expected_version":%q,"regular_price":"19"}`, id, readSnapshot(t, h.tool(k, "get_product", read, true)).Version), false)
	var list struct{ Version string }
	if err := json.Unmarshal([]byte(h.tool(k, "list_variations", read, true)), &list); err != nil {
		t.Fatal(err)
	}
	edit := fmt.Sprintf(`{"product_id":%d,"expected_version":%q,"variations":[{"id":%d,"regular_price":"17.00"}]}`, id, list.Version, vid)
	h.tool(k, "update_variations", strings.Replace(edit, `"17.00"`, `"17.00","stock_quantity":5`, 1), false)
	mixed := strings.Replace(edit, `}]}`, `},{"id":99999999,"regular_price":"14.00"}]}`, 1)
	result := h.tool(k, "update_variations", mixed, true)
	if !strings.Contains(result, `"failed":[{"id":99999999`) || !strings.Contains(result, "17") {
		t.Fatal("variant batch", result)
	}
	h.tool(k, "update_variations", strings.Replace(edit, "17.00", "19.00", 1), false)
	id = readSnapshot(t, h.tool(k, "create_product_draft", `{"name":"Hat","idempotency_key":"hat-draft-1234567"}`, true)).ID
	track := fmt.Sprintf(`{"product_id":%d,"expected":{"manage_stock":false,"stock_status":"instock","quantity":null},"next":{"manage_stock":true,"stock_status":"instock","quantity":8}}`, id)
	h.tool(k, "set_stock_state", track, true)
	h.tool(k, "set_stock_state", strings.Replace(track, "8}", "9}", 1), false)
	h.tool(k, "set_inventory", fmt.Sprintf(`{"product_id":%d,"expected_quantity":8,"quantity":6}`, id), true)
}

func TestMCPPromotionLifecycle(t *testing.T) {
	h := newPublicHarness(t, nil)
	k := h.token("discounts.read", "discounts.write")
	auto := `{"idempotency_key":"automatic-12345678","title":"5 off","method":"automatic","kind":"fixed","amount_minor":500,"currency":"USD","starts_at":"2026-01-01T00:00:00Z"}`
	first := h.tool(k, "create_discount_draft", auto, true)
	if h.tool(k, "create_discount_draft", auto, true) != first {
		t.Fatal("replayed draft")
	}
	h.tool(k, "create_discount_draft", strings.Replace(auto, "500", "600", 1), false)
	row := readSnapshot(t, h.tool(k, "create_discount_draft", `{"idempotency_key":"store-offer-12345","code":"WINTER","basis_points":1000,"starts_at":"2026-01-01T00:00:00Z"}`, true))
	args := fmt.Sprintf(`{"discount_id":%d}`, row.ID)
	patch := fmt.Sprintf(`{"discount_id":%d,"expected_revision":%d,"status":"active","basis_points":1500,"usage_limit":30}`, row.ID, row.Revision)
	h.tool(k, "update_discount_rule", patch, true)
	h.tool(k, "update_discount_rule", strings.Replace(patch, "1500", "1200", 1), false)
	live := h.tool(k, "get_discount_rule", args, true)
	if !strings.Contains(live, `"status":"active"`) || !strings.Contains(live, `"basis_points":1500`) {
		t.Fatal(live)
	}
	version := readSnapshot(t, live).Revision
	preview := h.tool(k, "get_discount_preview", fmt.Sprintf(`{"discount_id":%d,"currency":"USD","lines":[{"quantity":1,"base_minor":1000}]}`, row.ID), true)
	if !strings.Contains(preview, `"total_minor":150`) {
		t.Fatal(preview)
	}
	for _, test := range []struct{ name, fields string }{{"issue_discount_code", `"code":"FLASH"`}, {"rename_discount_code", `"code":"PROMO"`}, {"archive_discount_code", ""}, {"update_discount_rule", `"status":"draft"`}} {
		cmd := fmt.Sprintf(`{"discount_id":%d,"expected_revision":%d`, row.ID, version)
		if test.fields != "" {
			cmd += "," + test.fields
		}
		if test.name == "rename_discount_code" || test.name == "archive_discount_code" {
			var codes struct{ Data []snapshot }
			if err := json.Unmarshal([]byte(h.tool(k, "list_discount_codes", args, true)), &codes); err != nil || len(codes.Data) != 2 {
				t.Fatal(codes, err)
			}
			cmd += fmt.Sprintf(`,"code_id":%d`, codes.Data[1].ID)
		}
		h.tool(k, test.name, cmd+"}", true)
		version++
	}
	if !strings.Contains(h.tool(k, "get_discount_rule", args, true), `"status":"draft"`) {
		t.Fatal("discount still active")
	}
}

func TestMCPCollectionEdit(t *testing.T) {
	h := newPublicHarness(t, nil)
	k := h.token("collections.read", "collections.write")
	row := readSnapshot(t, h.tool(k, "create_hidden_collection", `{"idempotency_key":"merchandise-12345","title":"Sale","content":"Keep"}`, true))
	cmd := fmt.Sprintf(`{"collection_id":%d,"expected_version":%q,"title":"Weekend","storefront_visible":true}`, row.ID, row.Version)
	h.tool(k, "update_collection", cmd, true)
	h.tool(k, "update_collection", strings.Replace(cmd, "Weekend", "Stale", 1), false)
	data := h.tool(k, "get_collection", fmt.Sprintf(`{"collection_id":%d}`, row.ID), true)
	for _, v := range []string{"Keep", "Weekend", `"storefront_visible":true`} {
		if !strings.Contains(data, v) {
			t.Fatal(data)
		}
	}
}

func TestMCPOrderOperations(t *testing.T) {
	h := newPublicHarness(t, nil)
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.orders(id,order_state,updated_at) VALUES(300,'pending',now())`); err != nil {
		t.Fatal(err)
	}
	r := h.token("orders.read")
	w := h.token("orders.write")
	args := `{"order_id":300}`
	h.tool(r, "list_order_refunds", args, true)
	h.tool(r, "list_order_discount_allocations", args, true)
	if !strings.Contains(h.tool(r, "list_orders", `{"updated_after":"2020-01-01T00:00:00Z"}`, true), `"id":300`) {
		t.Fatal("missing order")
	}
	note := `{"order_id":300,"text":"Keep upright","idempotency_key":"packing-note-12345"}`
	for range 2 {
		h.tool(w, "add_order_note", note, true)
	}
	if strings.Count(h.tool(r, "list_order_notes", args, true), "Keep upright") != 1 {
		t.Fatal("duplicated note")
	}
	cmd := `{"order_id":300,"expected_status":"pending","status":"processing"}`
	if h.rpc(r, invoke("set_order_status", cmd)).Code != 403 {
		t.Fatal("read-only transition")
	}
	if strings.Contains(h.tool(w, "set_order_status", cmd, true), "customer") {
		t.Fatal("write-only credential saw profile")
	}
	h.tool(w, "set_order_status", strings.Replace(cmd, "processing", "completed", 1), false)
	h.tool(w, "set_order_status", `{"order_id":300,"expected_status":"processing","status":"cancelled"}`, false)
	if !strings.Contains(h.tool(r, "get_order", args, true), `"status":"processing"`) {
		t.Fatal("stale transition")
	}
}

func TestMCPFulfillment(t *testing.T) {
	h := newPublicHarness(t, nil)
	_, capID := seedOrderShop(t, h.db, h.store)
	log := audit.New(audit.Deps{DB: h.db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	svc := orders.New(orders.Deps{DB: h.db, Audit: log})
	id, lines := placeOrder(t, svc, audit.Actor{StoreID: h.store, UserID: h.user}, orders.ManualOrder{LineItems: []orders.ManualLine{{ProductID: capID, Quantity: 3}}})
	reader := h.token("orders.read")
	queue := h.tool(reader, "list_order_queue", `{"fulfillment":"unfulfilled"}`, true)
	if !strings.Contains(queue, fmt.Sprintf(`"id":%d`, id)) {
		t.Fatal(queue)
	}
	h.tool(reader, "list_order_queue", `{"after":"2026-02-31"}`, false)
	slips := h.tool(reader, "get_packing_slips", fmt.Sprintf(`{"order_ids":[%d]}`, id), true)
	if !strings.Contains(slips, "Cap") || strings.Contains(slips, "regular_price") {
		t.Fatal("packing slip")
	}
	k := h.token("shipments.write")
	args := func(n int) string { return fmt.Sprintf(`{"order_id":%d,`, id) + shipmentBody(lines[0], n)[1:] }
	h.tool(k, "create_shipment", args(4), false)
	var first, again shipmentAnswer
	for _, out := range []*shipmentAnswer{&first, &again} {
		if err := json.Unmarshal([]byte(h.tool(k, "create_shipment", args(2), true)), out); err != nil {
			t.Fatal(err)
		}
	}
	if !first.Data.Created || again.Data.Created || first.Data.Shipment.ID != again.Data.Shipment.ID {
		t.Fatal("shipment replay")
	}
	undo := fmt.Sprintf(`{"order_id":%d,"shipment_id":%d}`, id, first.Data.Shipment.ID)
	h.tool(h.token("shipments.write"), "undo_shipment", undo, false)
	h.tool(k, "undo_shipment", undo, true)
}

func TestMCPSalesReport(t *testing.T) {
	h := newPublicHarness(t, nil)
	seedOrderShop(t, h.db, h.store)
	k := h.token("orders.read")
	h.tool(k, "get_sales_report", `{"today":true,"start":"2026-01-01"}`, false)
	report := h.tool(k, "get_sales_report", `{"today":true}`, true)
	if !strings.Contains(report, `"currency":"EUR"`) || !strings.Contains(report, `"previous"`) || strings.Contains(report, "low_stock") || strings.Contains(report, "sessions") {
		t.Fatal(report)
	}
}

func TestMCPServiceDesk(t *testing.T) {
	h := newPublicHarness(t, nil)
	k := h.token("forms.read", "subscriptions.read", "customers.read")
	id := seedCustomer(t, h, "shopper@example.test", 1)
	seedCustomer(t, h, "other@example.test", 1)
	rows := h.tool(k, "search_customers", `{"q":"shopper@","min_orders":"1"}`, true)
	if !strings.Contains(rows, "shopper@example.test") || strings.Contains(rows, "other@example.test") || strings.Contains(rows, "must-not-leak") {
		t.Fatal(rows)
	}
	h.tool(k, "get_subscription", fmt.Sprintf(`{"subscription_id":%d}`, id), true)
	form, err := forms.New(h.db).Save(t.Context(), 0, forms.FormDefinition{Title: "Wholesale", Handle: "wholesale", Status: "active", NotifyEmails: []string{"team@example.test"}, Fields: []forms.FormField{{ID: "name", Type: "text", Label: "Name"}}}, "form-create-12345", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	list := h.tool(k, "list_forms", "{}", true)
	if !strings.Contains(list, "Wholesale") || strings.Contains(list, "team@example.test") {
		t.Fatal(list)
	}
	h.tool(k, "list_form_submissions", fmt.Sprintf(`{"form_id":%d}`, form.ID), true)
}

func TestMCPReviews(t *testing.T) {
	h := newPublicHarness(t, nil)
	k := h.token("reviews.read", "reviews.write", "reviews.settings")
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.review_records(source_id,id,product_id,rating,body,author,author_email) VALUES($1,1234,9,5,'Worth it','Shopper','private@example.test')`, h.store); err != nil {
		t.Fatal(err)
	}
	var rows struct{ Data struct{ Items []snapshot } }
	data := h.tool(k, "list_reviews", `{"status":"hold"}`, true)
	if err := json.Unmarshal([]byte(data), &rows); err != nil || len(rows.Data.Items) != 1 || strings.Contains(data, "private@example.test") {
		t.Fatal(data, err)
	}
	approve := fmt.Sprintf(`{"review_id":1234,"expected_version":%q,"action":"approve","idempotency_key":"approve-review-123"}`, rows.Data.Items[0].Version)
	item := readSnapshot(t, h.tool(k, "moderate_review", approve, true))
	h.tool(k, "moderate_review", strings.Replace(strings.Replace(approve, "approve", "spam", 1), "approve-review-123", "mark-as-spam-1234", 1), false)
	reply := fmt.Sprintf(`{"review_id":1234,"expected_version":%q,"action":"reply","text":"Thanks","idempotency_key":"reply-review-1234"}`, item.Version)
	first := h.tool(k, "moderate_review", reply, true)
	if h.tool(k, "moderate_review", reply, true) != first {
		t.Fatal("reply replay")
	}
	h.tool(k, "get_review_media", `{"media_id":9999}`, false)
	h.tool(k, "list_review_invitations", "{}", true)
	h.tool(k, "send_review_invitation", `{"order_id":9999}`, false)
	var policy struct{ Data struct{ Version int64 } }
	if err := json.Unmarshal([]byte(h.tool(k, "get_review_settings", "{}", true)), &policy); err != nil {
		t.Fatal(err)
	}
	cmd := fmt.Sprintf(`{"expected_version":%d,"enabled":false,"delay_days":14,"reminder_days":0}`, policy.Data.Version)
	h.tool(k, "update_review_settings", cmd, true)
	h.tool(k, "update_review_settings", strings.Replace(cmd, "14", "20", 1), false)
}

func TestMCPRecoveries(t *testing.T) {
	h := newPublicHarness(t, nil)
	k := h.token("recoveries.read", "recoveries.write")
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.products(id,title,slug,status,product_kind) VALUES(4103,'Mug','mug','active','simple')`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(t.Context(), `INSERT INTO commerce.checkout_cart_commits(source_id,session_hash,revision,generation,selection,quote_digest,quote,quote_expires,abandon_at)
 VALUES($1,$2,1,1,'{"lines":[{"key":"a","id":4103,"quantity":1}],"billing":{"email":"buyer@example.test"}}',$2,'{"currency":"USD","decimals":2,"total":200,"items":1}',now()+interval '1 hour',now())`, h.store, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(t.Context(), `SELECT commerce.publish_checkout_abandonment()`); err != nil {
		t.Fatal(err)
	}
	var list struct{ Data struct{ Items []snapshot } }
	if err := json.Unmarshal([]byte(h.tool(k, "list_recoveries", `{"state":"abandoned"}`, true)), &list); err != nil || len(list.Data.Items) != 1 {
		t.Fatal(list, err)
	}
	item := list.Data.Items[0]
	read := fmt.Sprintf(`{"recovery_id":%d}`, item.ID)
	cmd := fmt.Sprintf(`{"recovery_id":%d,"expected_version":%q}`, item.ID, item.Version)
	if !strings.Contains(h.tool(k, "issue_recovery_link", cmd, true), "https://shop.test/checkouts/recover/") {
		t.Fatal("link unavailable")
	}
	h.tool(k, "issue_recovery_link", cmd, false)
	item = readSnapshot(t, h.tool(k, "get_recovery", read, true))
	h.tool(k, "manage_recovery", fmt.Sprintf(`{"recovery_id":%d,"expected_version":%q,"action":"revoke-link"}`, item.ID, item.Version), true)
	if !strings.Contains(h.tool(k, "get_recovery", read, true), `"link_active":false`) {
		t.Fatal("link not revoked")
	}
}
