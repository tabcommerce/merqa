package publicapi_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/orders"
)

// TestPublicOrderFulfillmentLocations: orders.read exposes fulfillment_locations (only the location and
// per-line quantities) and each shipment's location_id; shipments.write accepts location_id and answers
// the store's location refusals (public-admin-api.md, inventory-operations.md "Order locations").
func TestPublicOrderFulfillmentLocations(t *testing.T) {
	s := shipmentHarness(t)
	s.exec(`UPDATE commerce.stock_locations SET name='Paris depot',address_fields='{"city":"Paris","postcode":"75001","address":"1 Rue Test","state":"IDF","phone":"0100000000"}' WHERE location_id=3`)
	// Two tees at the first location and one at the second: an order of three ships from both.
	s.stock(3, 2)
	s.stock(5, 1)
	id, lines := s.order(orders.ManualLine{ProductID: s.tee, Quantity: 3})
	path := fmt.Sprintf("/orders/%d", id)
	tok := s.token("orders.read", "shipments.write")
	type answer struct {
		Data struct {
			FulfillmentLocations []map[string]any `json:"fulfillment_locations"`
			Shipments            []struct {
				LocationID *int64 `json:"location_id"`
			} `json:"shipments"`
		} `json:"data"`
	}
	read := func() (answer, string) {
		t.Helper()
		w := s.call("GET", path, "", tok)
		var got answer
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
			t.Fatalf("order: %d %s", w.Code, w.Body.String())
		}
		return got, w.Body.String()
	}
	got, raw := read()
	if len(got.Data.FulfillmentLocations) != 2 {
		t.Fatalf("fulfillment_locations: %s", raw)
	}
	first, _ := json.Marshal(got.Data.FulfillmentLocations[0])
	if string(first) != fmt.Sprintf(`{"address":"1 Rue Test","city":"Paris","country_code":"FR","lines":[{"backorder":false,"item_id":%d,"quantity":2,"unfulfilled":2}],"location_id":3,"name":"Paris depot","phone":"0100000000","postcode":"75001","state":"IDF"}`, lines[0]) {
		t.Errorf("first location: %s", first)
	}
	if second := got.Data.FulfillmentLocations[1]; second["location_id"] != float64(5) || second["country_code"] != "DE" {
		t.Errorf("second location: %v", second)
	}
	for _, internal := range []string{"location_version", "location_needed", "fulfillment_plan", "owner_id", "balance"} {
		if strings.Contains(raw, internal) {
			t.Errorf("internal %q leaked: %s", internal, raw)
		}
	}

	// The store's location refusals are 422 with their code: items that span locations need one named,
	// and a named location must hold what ships from it.
	body := func(key string, quantity int, location string) string {
		return fmt.Sprintf(`{"idempotency_key":"shippo-label-loc_%s","items":[{"line_item_id":%d,"quantity":%d}]%s}`, key, lines[0], quantity, location)
	}
	if w := s.call("POST", path+"/shipments", body("000000001", 3, ""), tok); w.Code != 422 || errorCode(w) != "location_required" {
		t.Errorf("no location for items at two: %d %s", w.Code, w.Body.String())
	}
	if w := s.call("POST", path+"/shipments", body("000000002", 3, `,"location_id":3`), tok); w.Code != 422 || errorCode(w) != "location_mismatch" {
		t.Errorf("more than the location holds: %d %s", w.Code, w.Body.String())
	}
	if w := s.call("POST", path+"/shipments", body("000000003", 1, `,"location_id":9`), tok); w.Code != 422 || errorCode(w) != "location_mismatch" {
		t.Errorf("a location the order is not planned at: %d %s", w.Code, w.Body.String())
	}
	if w := s.call("POST", path+"/shipments", body("000000004", 1, `,"location_id":-1`), tok); w.Code != 422 {
		t.Errorf("negative location: %d %s", w.Code, w.Body.String())
	}
	if s.fulfillments(id) != 0 {
		t.Fatalf("a refused shipment was written: %d", s.fulfillments(id))
	}

	// shipments.write carries location_id to the fulfilment and answers it.
	w := s.call("POST", path+"/shipments", body("000000005", 2, `,"location_id":3`), tok)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"location_id":3`) {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	got, raw = read()
	if len(got.Data.Shipments) != 1 || got.Data.Shipments[0].LocationID == nil || *got.Data.Shipments[0].LocationID != 3 {
		t.Errorf("shipments: %s", raw)
	}
	if line := got.Data.FulfillmentLocations[0]["lines"].([]any)[0].(map[string]any); line["unfulfilled"] != float64(0) {
		t.Errorf("the first location still has units to ship: %v", line)
	}
	if line := got.Data.FulfillmentLocations[1]["lines"].([]any)[0].(map[string]any); line["unfulfilled"] != float64(1) {
		t.Errorf("the second location's unit: %v", line)
	}
}
