package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestWorkspaceLedgerRefundFulfillment(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 2}, ManualLine{ProductID: s.ebook, Quantity: 1})
	s.paid(id)
	line := s.order(id).LineItems[0].ID
	check := func(want string, pending int) {
		t.Helper()
		o := s.order(id)
		workspace, err := s.svc.Annotations(ctx, s.actor.StoreID, id)
		if err != nil || workspace.Fulfillment != want || o.LineItems[0].PendingQuantity != pending || o.LineItems[1].PendingQuantity != 0 {
			t.Fatalf("detail: %s, want %s with %d pending: %v", workspace.Fulfillment, want, pending, err)
		}
		for _, filter := range []string{"", "unfulfilled", "partially_fulfilled", "fulfilled", "not_required"} {
			result, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 1, Fulfillment: filter})
			count := 0
			if filter == "" || filter == want {
				count = 1
			}
			if err != nil || result.Total != count || len(result.Items) != count || (count == 1 && (result.Items[0].ID != id || result.Items[0].Fulfillment != want || result.Items[0].ItemsCount != 3)) {
				t.Fatalf("filter %q, want %d orders in state %s: %+v, %v", filter, count, want, result, err)
			}
		}
	}
	refund := func() {
		t.Helper()
		s.exec(`WITH r AS (INSERT INTO commerce.order_refunds(order_id,ledger_refund_id,kind,amount,tax_amount,refund_shipping,restocked)
        VALUES($1,gen_random_uuid(),'provider',23.8,3.8,false,false) RETURNING id)
        INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) SELECT $1,id,$2,1,20,3.8 FROM r`, id, line)
	}
	ship := func() int64 {
		t.Helper()
		o, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
		if err != nil {
			t.Fatal(err)
		}
		return o.Shipments[0].ID
	}
	shipment := ship()
	check("partially_fulfilled", 1)
	refund()
	check("fulfilled", 0)
	if _, err := s.svc.DeleteShipment(ctx, s.actor, id, shipment); err != nil {
		t.Fatal(err)
	}
	check("unfulfilled", 1)
	ship()
	check("fulfilled", 0)
	refund()
	check("not_required", 0)
}

// A shipment of a subsequently refunded line cannot cover another line.
func TestWorkspaceFulfillmentByLine(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	second := s.product("Scarf", "10.00", false, false)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1}, ManualLine{ProductID: second, Quantity: 1})
	s.paid(id)
	lines := s.order(id).LineItems
	if _, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: lines[0].ID, Quantity: 1}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "23.80", Items: []RefundLine{{ID: lines[0].ID, Quantity: 1}}, IdempotencyKey: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		detail := s.order(id)
		annotations, err := s.svc.Annotations(ctx, s.actor.StoreID, id)
		if err != nil || annotations.Fulfillment != want || detail.FulfillmentStatus != want {
			t.Fatalf("detail %s, workspace %s, want %s: %v", detail.FulfillmentStatus, annotations.Fulfillment, want, err)
		}
		page, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 1, Fulfillment: want})
		if err != nil || len(page.Items) != 1 || page.Items[0].Fulfillment != want {
			t.Fatalf("expected %s: %+v %v", want, page, err)
		}
	}
	check("partially_fulfilled")
	s.exec(`WITH r AS (INSERT INTO commerce.order_returns(order_id,status) VALUES($1,'received') RETURNING id)
 INSERT INTO commerce.order_return_lines(order_id,return_id,line_id,authorized_qty,received_qty,other_qty) SELECT $1,id,$2,1,1,1 FROM r`, id, lines[1].ID)
	check("fulfilled")
}
