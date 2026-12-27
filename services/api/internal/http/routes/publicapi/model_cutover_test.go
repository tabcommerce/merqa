package publicapi_test

import (
	"fmt"
	"strings"
	"testing"

	"tabcommerce.io/api/internal/modules/orders"
)

func TestNativeCommerceClientsAfterCutover(t *testing.T) {
	s := shipmentHarness(t)
	s.stock(3, 2)
	key, credential := s.credential("orders.read", "shipments.write", "products.read", "products.write")
	reader := s.token("products.read", "orders.read")
	product := fmt.Sprintf("/products/%d", s.cap)
	change := `{"product":{"name":"Blue cap"}}`
	if w := s.call("PATCH", product, change, reader); w.Code != 403 {
		t.Fatalf("read-only patch: %d", w.Code)
	}
	if w := s.call("PATCH", product, change, key); w.Code != 200 {
		t.Fatalf("patch: %d %s", w.Code, w.Body)
	}
	if w := s.call("GET", product, "", reader); w.Code != 200 || !strings.Contains(w.Body.String(), "Blue cap") {
		t.Fatalf("product: %d %s", w.Code, w.Body)
	}
	type page struct{ Nodes []struct{ ID int64 } }
	seen := map[int64]bool{}
	for n := 1; n <= 2; n++ {
		p := readPublic[page](t, s.publicHarness, fmt.Sprintf("/products?page=%d&per_page=1", n), reader)
		if len(p.Nodes) != 1 || seen[p.Nodes[0].ID] {
			t.Fatalf("page %d: %+v", n, p)
		}
		seen[p.Nodes[0].ID] = true
	}
	if !seen[s.tee] || !seen[s.cap] {
		t.Fatal(seen)
	}
	id, lines := s.order(orders.ManualLine{ProductID: s.tee, Quantity: 1})
	path := fmt.Sprintf("/orders/%d", id)
	body := shipmentBody(lines[0], 1)
	if w := s.call("POST", path+"/shipments", body, reader); w.Code != 403 {
		t.Fatalf("read-only shipment: %d", w.Code)
	}
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- s.call("POST", path+"/shipments", body, key).Code }()
	}
	a, b := <-results, <-results
	if !((a == 201 && b == 200) || (a == 200 && b == 201)) {
		t.Fatalf("shipment and replay: %d %d", a, b)
	}
	order := readPublic[struct{ Shipments []struct{ ID int64 } }](t, s.publicHarness, path, reader)
	if len(order.Shipments) != 1 || order.Shipments[0].ID <= 0 {
		t.Fatal(order)
	}
	if err := s.tokens.Revoke(t.Context(), s.user, s.store, credential); err != nil {
		t.Fatal(err)
	}
	if w := s.call("POST", path+"/shipments", body, key); w.Code != 401 || s.fulfillments(id) != 1 {
		t.Fatalf("revoked replay: %d", w.Code)
	}
}
