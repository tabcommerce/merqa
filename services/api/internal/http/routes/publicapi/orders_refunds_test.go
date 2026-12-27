package publicapi_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/orders"
	platformhttp "tabcommerce.io/platform/http"
)

func TestOrderRefundsListMatchesLedger(t *testing.T) {
	s := shipmentHarness(t)
	key := s.token("orders.read")
	id, lines := s.order(orders.ManualLine{ProductID: s.cap, Quantity: 2})
	path := fmt.Sprintf("/orders/%d/refunds?per_page=1", id)
	type page = platformhttp.Connection[map[string]any]
	empty := readPublic[page](t, s.publicHarness, path, key)
	if empty.Nodes == nil || len(empty.Nodes) != 0 {
		t.Fatal(empty)
	}
	op, err := s.orders.Operations(t.Context(), s.store, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.orders.Operate(t.Context(), s.actor, id, "mark-paid", "", orders.OperationInput{Key: uuid.NewString(), ExpectedVersion: op.Version}); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		order, err := s.orders.Refund(t.Context(), s.actor, id, orders.RefundInput{Amount: "7.50", Reason: "private", Items: []orders.RefundLine{{ID: lines[0], Quantity: 1}}, IdempotencyKey: uuid.NewString()})
		if err != nil || order.TotalRefunded != []string{"7.50", "15.00"}[i] {
			t.Fatalf("refund %d: %s %v", i, order.TotalRefunded, err)
		}
	}
	var prev float64
	url := path
	for i := range 2 {
		p := readPublic[page](t, s.publicHarness, url, key)
		if len(p.Nodes) != 1 || p.PageInfo.HasNextPage != (i == 0) {
			t.Fatal(p)
		}
		n := p.Nodes[0]
		if len(n) != 5 || n["currency"] != "EUR" || n["amount"] != "7.50" || n["id"].(float64) <= prev {
			t.Fatal(n)
		}
		prev = n["id"].(float64)
		a := n["lines"].([]any)[0].(map[string]any)
		if len(a) != 5 || a["line_id"] != float64(lines[0]) || a["net"] != "7.50" || a["tax"] != "0.00" || a["quantity"] != 1.0 || a["shipping"] != false {
			t.Fatal(a)
		}
		url = path + "&cursor=" + p.PageInfo.EndCursor
	}
	// The payment projection links the original product and shipping rows.
	s.exec(`INSERT INTO commerce.orders(id,currency,price_decimals,refunded_total) VALUES(900,'KWD',3,1.234)`)
	s.exec(`INSERT INTO commerce.order_lines(order_id,id,quantity,total_net,total_tax) VALUES(900,3,1,1,0.034)`)
	s.exec(`INSERT INTO commerce.order_shipping_lines(order_id,id,amount) VALUES(900,6,0.2)`)
	s.exec(`INSERT INTO commerce.order_refunds(id,order_id,kind,provider_reference,ledger_refund_id,amount,tax_amount) VALUES(900,900,'payment','private',gen_random_uuid(),1.234,0.034)`)
	s.exec(`INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,shipping_id,quantity,net,tax)
    VALUES(900,900,3,NULL,1,1,0.034),(900,900,NULL,6,0,0.2,0)`)
	p := readPublic[page](t, s.publicHarness, "/orders/900/refunds", key)
	b, _ := json.Marshal(p.Nodes)
	if strings.Contains(string(b), "private") || p.Nodes[0]["amount"] != "1.234" || p.Nodes[0]["currency"] != "KWD" {
		t.Fatal(string(b))
	}
	allocations, _ := json.Marshal(p.Nodes[0]["lines"])
	if string(allocations) != `[{"line_id":3,"net":"1.000","quantity":1,"shipping":false,"tax":"0.034"},{"line_id":6,"net":"0.200","quantity":0,"shipping":true,"tax":"0.000"}]` {
		t.Fatal(string(allocations))
	}
	for path, status := range map[string]int{"/orders/999/refunds": 404, "/orders/900/refunds?per_page=101": 422} {
		if w := s.call("GET", path, "", key); w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
