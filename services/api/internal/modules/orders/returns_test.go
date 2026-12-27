package orders

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestReturnOnlyShippedPhysicalUnits(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 3}, ManualLine{ProductID: s.ebook, Quantity: 1})
	s.paid(id)
	order := s.order(id)
	shirt, ebook := order.LineItems[0].ID, order.LineItems[1].ID
	run := func(action, rid string, line int64, n int) (OperationOutcome, error) {
		restock := true
		return s.svc.Operate(ctx, s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, Quantity: n, Restock: &restock}}})
	}
	for _, line := range []int64{shirt, ebook} {
		_, err := run("return-authorize", "", line, 1)
		refused(t, err, 409, "return_unavailable")
	}
	_, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirt, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = run("return-authorize", "", shirt, 3)
	refused(t, err, 409, "return_unavailable")
	ret, err := run("return-authorize", "", shirt, 2)
	if err != nil || ret.ReturnID == "" {
		t.Fatalf("authorize: %+v %v", ret, err)
	}
	_, err = run("return-authorize", "", shirt, 1)
	refused(t, err, 409, "return_unavailable")
	if _, err := s.svc.UpdateShipment(ctx, s.actor, id, s.order(id).Shipments[0].ID, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirt, Quantity: 3}}}); err == nil {
		t.Fatal("correction severed the return's original shipment link")
	}
	if _, err := s.svc.DeleteShipment(ctx, s.actor, id, s.order(id).Shipments[0].ID); err == nil {
		t.Fatal("removed a shipment with an active return")
	}
	before := s.balance(s.shirt, 12)
	for i, state := range []string{"partial", "received"} {
		got, err := run("return-receive", ret.ReturnID, shirt, 1)
		if err != nil || got.Status != "saved" {
			t.Fatalf("receive: %+v %v", got, err)
		}
		ops, err := s.svc.Operations(ctx, s.actor.StoreID, id)
		if err != nil || len(ops.Returns) != 1 || ops.Returns[0].Status != state || len(ops.Returns[0].Receipts) != i+1 || ops.Returns[0].Lines[0].Restocked != i+1 || s.balance(s.shirt, 12) != before+int64(i+1) {
			t.Fatalf("receipt %d: %+v %v", i, ops, err)
		}
	}
	if _, err := s.svc.UpdateShipment(ctx, s.actor, id, s.order(id).Shipments[0].ID, ShipmentInput{Items: []ShipmentItem{{LineItemID: shirt, Quantity: 2}}, TrackingNumber: "updated"}); err != nil {
		t.Fatalf("tracking edit: %v", err)
	}
	if got := s.order(id).LineItems[0].PendingQuantity; got != 1 {
		t.Fatalf("still unshipped: %d, want 1", got)
	}
	page, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 10, Fulfillment: "partially_fulfilled", Service: "completed"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Service != "completed" {
		t.Fatalf("after return: %+v %v", page, err)
	}
	in := OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Lines: []OperationLine{{ProductID: s.shirt, Quantity: 1}}}
	exchange := func() (OperationOutcome, error) {
		return s.svc.Operate(ctx, s.actor, id, "return-exchange", ret.ReturnID, in)
	}
	result, err := exchange()
	if err != nil || result.ReplacementID == 0 || s.order(result.ReplacementID).Status != "pending" {
		t.Fatalf("replacement: %+v %v", result, err)
	}
	if replay, err := exchange(); err != nil || replay.ReplacementID != result.ReplacementID {
		t.Fatalf("replayed: %+v %v", replay, err)
	}
	original, err := s.svc.Operations(ctx, s.actor.StoreID, id)
	if err != nil || len(original.Returns) != 1 || original.Returns[0].ReplacementID != result.ReplacementID {
		t.Fatalf("missing forward link: %+v %v", original, err)
	}
	replacement, err := s.svc.Operations(ctx, s.actor.StoreID, result.ReplacementID)
	if err != nil {
		t.Fatal(err)
	}
	src := replacement.ExchangeSource
	if src == nil {
		t.Fatal("no exchange source")
	}
	if src.OrderID != id || src.OrderNumber != order.Number || src.ReturnID != ret.ReturnID || len(src.Lines) != 1 || src.Lines[0].Quantity != 2 || src.Lines[0].Name != order.LineItems[0].Name {
		t.Fatalf("wrong exchange source: %+v", src)
	}
	raw, _ := json.Marshal(original)
	var plain map[string]any
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	if _, ok := plain["exchange_source"]; ok {
		t.Fatal("an original order is not a replacement")
	}
	if s.balance(s.shirt, 12) != before+1 || s.order(id).TotalRefunded != "0.00" {
		t.Fatal("duplicate stock or payment effect")
	}
	refund := RefundInput{IdempotencyKey: uuid.NewString(), Amount: "23.80", Restock: true, Items: []RefundLine{{ID: shirt, Quantity: 1}}}
	_, err = s.svc.Refund(ctx, s.actor, id, refund)
	refused(t, err, 409, "return_already_received")
	refund.Restock = false
	refund.IdempotencyKey = uuid.NewString()
	got, err := s.svc.Refund(ctx, s.actor, id, refund)
	if err != nil || got.LineItems[0].PendingQuantity != 1 || got.TotalRefunded != "23.80" || s.balance(s.shirt, 12) != before+1 {
		t.Fatalf("settling a received return changed shipping or stock: %+v %v", got, err)
	}
}
