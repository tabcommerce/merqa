package woocompat_test

import (
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/audit"
	"tabcommerce.io/api/internal/modules/orders"
	"tabcommerce.io/platform/pgtest"
)

func TestERPContractAcrossCutover(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	actor := audit.Actor{StoreID: pgtest.Store(t, f.db)}
	native := orders.New(orders.Deps{DB: f.db})
	if _, err := f.db.Exec(ctx, `UPDATE commerce.orders SET number='N-710',price_decimals=2,
 business_purchase='{"location_id":"82","company":"Private Co"}',billing_address='{"city":"Paris"}',shipping_address='{"city":"Nice"}',
 updated_at='2026-01-03 00:00:00+00' WHERE id=710;
 UPDATE commerce.order_lines SET subtotal_net=10,total_net=10 WHERE order_id=710`); err != nil {
		t.Fatal(err)
	}
	const query = "orders?status=processing&modified_after=2026-01-03T00:00:00Z&per_page=1"
	if w := f.call("GET", query, ""); w.Code != 200 || w.Header().Get("X-WP-Total") != "0" {
		t.Fatal("modified_after included its boundary", w.Code, w.Header())
	}
	prev, err := native.Annotations(ctx, actor.StoreID, 710)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := native.AnnotateOrder(ctx, actor, 710, orders.AnnotationInput{ExpectedVersion: prev.Version, Archived: true, Tags: []string{"priority", "private"}})
	if err != nil || !saved.Archived {
		t.Fatalf("annotate: %v", err)
	}
	w := f.call("GET", query, "")
	var page []map[string]any
	if w.Code != 200 || w.Header().Get("X-WP-Total") != "1" || w.Header().Get("X-WP-TotalPages") != "1" ||
		json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page) != 1 {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	detail := f.call("GET", "orders/710", "")
	var row map[string]any
	if detail.Code != 200 || json.Unmarshal(detail.Body.Bytes(), &row) != nil || !reflect.DeepEqual(row, page[0]) {
		t.Fatalf("order differs between detail and incremental read: %s / %s", detail.Body, w.Body)
	}
	if row["id"] != float64(710) || row["number"] != "N-710" || row["status"] != "processing" || row["currency"] != "EUR" || row["total"] != "10.00" ||
		row["billing"].(map[string]any)["city"] != "Paris" || row["shipping"].(map[string]any)["city"] != "Nice" {
		t.Fatal(row)
	}
	lines := row["line_items"].([]any)
	if len(lines) != 1 {
		t.Fatal(lines)
	}
	line := lines[0].(map[string]any)
	if line["id"] != float64(1) || line["product_id"] != float64(810) || line["total"] != "10.00" {
		t.Fatal(line)
	}
	for _, s := range []string{`"tags"`, `"archived"`, `"guest_checkout"`, `"business_purchase"`, `"business"`, "Private Co", "priority"} {
		if strings.Contains(w.Body.String(), s) {
			t.Fatalf("private data in ERP order: %s", s)
		}
	}
}

func TestERPCommandsUseCanonicalModel(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	store := pgtest.Store(t, f.db)
	native := orders.New(orders.Deps{DB: f.db})
	if _, err := f.db.Exec(ctx, `UPDATE commerce.orders SET archived=true,tags=ARRAY['a','b'] WHERE id=710`); err != nil {
		t.Fatal(err)
	}
	post := func(body string, status int) int64 {
		t.Helper()
		w := f.call("POST", "orders/710/notes", body)
		var got struct{ ID int64 }
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &got) != nil || status == 201 && got.ID <= 0 {
			t.Fatal(w.Code, w.Body.String())
		}
		return got.ID
	}
	const body = `{"note":"Packed"}`
	first := post(body, 201)
	// A later, unrelated note may have identical content. Replays must still
	// return the original receipt even beyond the native timeline's page limit.
	if _, err := f.db.Exec(ctx, `INSERT INTO commerce.order_notes(order_id,body,customer_visible,author_kind)
 SELECT 710,'Packed',false,'staff' FROM generate_series(1,501)`); err != nil {
		t.Fatal(err)
	}
	if got := post(body, 201); got != first {
		t.Fatalf("replayed note ID %d, want %d", got, first)
	}
	post(`{"note":"New"}`, 409)
	post(`{"note":"Packed","customer_note":true}`, 409)
	var count int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM commerce.order_notes WHERE order_id=710`).Scan(&count); err != nil || count != 502 {
		t.Fatalf("notes=%d, error=%v", count, err)
	}
	state, err := native.Annotations(ctx, store, 710)
	if err != nil || !state.Archived || !slices.Equal(state.Tags, []string{"a", "b"}) {
		t.Fatalf("ERP write changed native annotations: %v", err)
	}
}

// Freeze the previous adapter's key and digest independently of the new
// writer, with the owner binding recorded during migration. A later adjustment has already brought the owner's total down to 4.
func TestERPReplayAcrossCutover(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	var token uuid.UUID
	if err := f.db.QueryRow(ctx, "SELECT id FROM public.integration_tokens WHERE name='ERP'").Scan(&token); err != nil {
		t.Fatal(err)
	}
	request := uuid.NewSHA1(token, []byte("PUT products/id/810/fixture-products/810"))
	intent := sha256.Sum256([]byte(token.String() + "/810/0/17"))
	if _, err := f.db.Exec(ctx, `INSERT INTO commerce.inventory_operation_receipts
 (request_id,action,target_id,status,intent_digest,resource_id,expires_at,inventory_id)
 VALUES($1,'stock.set_total',810,'applied',$2,810,now()-interval '1 day',
 (SELECT inventory_id FROM commerce.stock_owners WHERE owner_id=810))`, request, intent[:]); err != nil {
		t.Fatal(err)
	}
	if w := f.call("PUT", "products/810", `{"stock_quantity":17}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.call("PUT", "products/810", `{"stock_quantity":18}`); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := f.db.Exec(ctx, `UPDATE commerce.products SET manage_stock=true WHERE id=811;
 INSERT INTO commerce.stock_owners(owner_id) VALUES(811);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(811,0,3)`); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	done := make(chan int, 2)
	for range 2 {
		go func() {
			<-start
			done <- f.call("PUT", "products/811/variations/812", `{"stock_quantity":7}`).Code
		}()
	}
	close(start)
	if first, second := <-done, <-done; first != 200 || second != 200 {
		t.Fatal("concurrent shared-stock replay", first, second)
	}
	for range 2 {
		if w := f.call("PUT", "orders/710", `{"status":"completed"}`); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if w := f.call("POST", "orders/710/shipment-trackings", `{"tracking_provider":"DHL","tracking_number":"replay"}`); w.Code/100 != 2 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	var ok bool
	if err := f.db.QueryRow(ctx, `SELECT (SELECT quantity=4 FROM commerce.stock_balances WHERE owner_id=810 AND location_id=0)
 AND NOT EXISTS (SELECT FROM commerce.stock_movements WHERE owner_id=810)
 AND (SELECT count(*)=1 AND max(owner_total)=7 FROM commerce.stock_movements WHERE owner_id=811)
 AND (SELECT count(*)=1 AND bool_and(tracking_number='replay') FROM commerce.order_fulfillments WHERE order_id=710)
 AND (SELECT count(*)=1 AND sum(quantity)=2 FROM commerce.order_fulfillment_lines WHERE order_id=710)`).Scan(&ok); err != nil || !ok {
		t.Fatal("replay changed a later balance or duplicated fulfillment", err)
	}
}
