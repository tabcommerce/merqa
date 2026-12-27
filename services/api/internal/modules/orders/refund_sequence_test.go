package orders

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

func TestRefundAndReceiptSequence(t *testing.T) {
	for _, tc := range []struct {
		name              string
		first, amountOnly bool
		want              int
	}{
		{"refund cancels a different unit", true, false, 0},
		{"refund settles a receipt", false, false, 1},
		{"unallocated cash does not cancel", true, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			ctx := t.Context()
			s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.shirt)
			s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
			s.stock(s.shirt, 13, 1)
			id, line := s.shippedOrder()
			s.paid(id)
			refund := func() {
				in := RefundInput{IdempotencyKey: uuid.NewString(), Amount: "23.80"}
				if !tc.amountOnly {
					in.Items = []RefundLine{{ID: line, Quantity: 1}}
				}
				for range 2 {
					if _, err := s.svc.Refund(ctx, s.actor, id, in); err != nil {
						t.Fatal(err)
					}
				}
			}
			ship := func(loc int64) error {
				_, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}})
				return err
			}
			if tc.first {
				refund()
			}
			if err := ship(12); err != nil {
				t.Fatal(err)
			}
			yes := true
			act := func(action, rid string) OperationOutcome {
				out, err := s.svc.Operate(ctx, s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, Quantity: 1, Restock: &yes}}})
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			act("return-receive", act("return-authorize", "").ReturnID)
			if !tc.first {
				refund()
			}
			order := s.order(id)
			if got := order.LineItems[0].PendingQuantity; got != tc.want {
				t.Errorf("pending=%d, want %d", got, tc.want)
			}
			if s.balance(s.shirt, 12) != 1 || s.balance(s.shirt, 13) != 0 {
				t.Fatal("incorrect stock credit")
			}
			status := "fulfilled"
			if tc.want > 0 {
				status = "partially_fulfilled"
			}
			page, err := s.svc.Workspace(ctx, s.actor.StoreID, WorkspaceQuery{Page: 1, PerPage: 5, Fulfillment: status})
			if err != nil || len(page.Items) != 1 || page.Items[0].Fulfillment != status || order.FulfillmentStatus != status {
				t.Errorf("list and detail must both be %s: %+v %s %v", status, page.Items, order.FulfillmentStatus, err)
			}
			items, err := sqlc.New(s.db).LabelCustomsLines(ctx, sqlc.LabelCustomsLinesParams{OrderID: id})
			var lines []shippedItem
			if err != nil || json.Unmarshal(items, &lines) != nil || len(lines) != tc.want || (tc.want == 1 && lines[0] != (shippedItem{LineID: line, Quantity: 1})) {
				t.Errorf("label: %s %v", items, err)
			}
			if tc.want == 0 {
				refused(t, ship(13), 422, "quantity_unavailable")
			} else if err := ship(13); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRefundKeepsShippedCoverageAfterReceipt(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 3})
	s.paid(id)
	line := s.order(id).LineItems[0].ID
	shipment := func(n int) ShipmentInput {
		return ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: n}}}
	}
	first, err := s.svc.CreateShipment(ctx, s.actor, id, shipment(1))
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	act := func(action, rid string) OperationOutcome {
		out, err := s.svc.Operate(ctx, s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, Quantity: 1, Restock: &yes}}})
		if err != nil || out.Status != "saved" {
			t.Fatal(out, err)
		}
		return out
	}
	act("return-receive", act("return-authorize", "").ReturnID)
	both, err := s.svc.CreateShipment(ctx, s.actor, id, shipment(2))
	if err != nil {
		t.Fatal(err)
	}
	var other int64
	for _, f := range both.Shipments {
		if f.ID != first.Shipments[0].ID {
			other = f.ID
		}
	}
	if _, err = s.svc.Refund(ctx, s.actor, id, RefundInput{IdempotencyKey: uuid.NewString(), Amount: "60.00", Items: []RefundLine{{ID: line, Quantity: 3}}}); err != nil {
		t.Fatal(err)
	}
	if s.count("SELECT count(*) FROM commerce.order_line_fulfillment WHERE line_id=$1 AND cancelled_qty=0 AND matched_return_qty=1 AND shipped_refund_qty=2 AND pending_qty=0", line) != 1 {
		t.Fatal("receipt or shipped refund was counted twice")
	}
	if _, err = s.db.Exec(ctx, "UPDATE commerce.order_refund_allocations SET cancelled_qty=1 WHERE line_id=$1", line); err == nil {
		t.Fatal("mutated a posted refund")
	}
	_, err = s.svc.UpdateShipment(ctx, s.actor, id, other, shipment(1))
	refused(t, err, 409, "shipment_linked")
	_, err = s.svc.DeleteShipment(ctx, s.actor, id, other)
	refused(t, err, 409, "shipment_linked")
	tracking := shipment(2)
	tracking.TrackingNumber = "PARCEL"
	if _, err = s.svc.UpdateShipment(ctx, s.actor, id, other, tracking); err != nil {
		t.Fatal(err)
	}
}
