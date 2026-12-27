package orders

import (
	"testing"

	"github.com/google/uuid"
)

func mixedShipmentOrder(t *testing.T, ordered int) (*shop, int64, int64) {
	t.Helper()
	s := newShop(t)
	s.exec("UPDATE commerce.products SET backorders='yes' WHERE id=$1", s.shirt)
	s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.shirt)
	s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
	s.stock(s.shirt, 13, 1)
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: ordered})
	s.paid(id)
	line := s.order(id).LineItems[0].ID
	return s, id, line
}

// The router puts the first warehouse's backorder before the next warehouse's
// physical row. A refund can cancel the backorder without touching either balance.
func TestShipmentCapacityPreservesPhysicalWarehouses(t *testing.T) {
	t.Run("second warehouse cannot borrow first warehouse backorder", func(t *testing.T) {
		s, id, line := mixedShipmentOrder(t, 3)
		loc := int64(13)
		_, err := s.svc.CreateShipment(t.Context(), s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 2}}})
		refused(t, err, 422, "location_mismatch")
	})

	for _, tc := range []struct {
		name            string
		ordered         int
		refund, restock bool
		first           int64
	}{
		{"cancel without restock", 3, true, false, 12},
		{"cancel with restock", 3, true, true, 13},
		{"one of two backorders cancelled", 4, true, true, 12},
		{"live backorder at first warehouse", 3, false, false, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, id, line := mixedShipmentOrder(t, tc.ordered)
			check := func(ready12, ready13, backorder int) {
				t.Helper()
				o := s.order(id)
				var a, b, waiting int
				for _, loc := range o.FulfillmentLocations {
					for _, l := range loc.Lines {
						if l.ItemID != line {
							t.Fatal("unexpected item")
						}
						switch {
						case l.Backorder:
							if loc.LocationID != 12 {
								t.Fatal("backorder moved away from its planned warehouse")
							}
							waiting += l.Unfulfilled
						case loc.LocationID == 12:
							a += l.Unfulfilled
						case loc.LocationID == 13:
							b += l.Unfulfilled
						default:
							t.Fatal("unexpected location")
						}
					}
				}
				if a != ready12 || b != ready13 || waiting != backorder || o.LineItems[0].PendingQuantity != ready12+ready13+backorder {
					t.Errorf("open at 12, 13, backordered: got %d, %d, %d (line pending %d), want %d, %d, %d", a, b, waiting, o.LineItems[0].PendingQuantity, ready12, ready13, backorder)
				}
			}
			waiting := tc.ordered - 2
			check(1, 1, waiting)
			if tc.refund {
				if _, err := s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: tc.restock, IdempotencyKey: uuid.NewString()}); err != nil {
					t.Fatal(err)
				}
				waiting--
				check(1, 1, waiting)
			}
			input := func(loc int64, n int) ShipmentInput {
				return ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: n}}}
			}
			before := s.version(id)
			for _, loc := range []int64{13, 12} {
				_, err := s.svc.CreateShipment(ctx, s.actor, id, input(loc, 2+waiting))
				refused(t, err, 422, "location_mismatch")
			}
			if s.version(id) != before || len(s.order(id).Shipments) != 0 {
				t.Fatal("rejected shipment changed the order")
			}
			first, err := s.svc.CreateShipment(ctx, s.actor, id, input(tc.first, 1+waiting))
			if err != nil {
				t.Fatal(err)
			}
			if tc.first == 12 {
				check(0, 1, 0)
			} else {
				check(1, 0, 0)
			}
			other := 25 - tc.first
			_, err = s.svc.CreateShipment(ctx, s.actor, id, input(tc.first, 1))
			refused(t, err, 422, "location_mismatch")
			complete, err := s.svc.CreateShipment(ctx, s.actor, id, input(other, 1))
			if err != nil {
				t.Fatal(err)
			}
			check(0, 0, 0)
			if len(first.Shipments) != 1 || len(complete.Shipments) != 2 {
				t.Fatal("expected one shipment per warehouse")
			}
			for _, shipment := range complete.Shipments {
				n := 1
				if shipment.ID == first.Shipments[0].ID {
					n += waiting
				}
				yes := true
				lines := []OperationLine{{ID: line, ShipmentID: shipment.ID, Quantity: n, Restock: &yes}}
				auth, err := s.svc.Operate(ctx, s.actor, id, "return-authorize", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: lines})
				if err != nil || auth.ReturnID == "" {
					t.Fatal(auth, err)
				}
				receipt := OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Lines: lines}
				for range 2 {
					out, err := s.svc.Operate(ctx, s.actor, id, "return-receive", auth.ReturnID, receipt)
					if err != nil || out.Status != "saved" {
						t.Fatal(out, err)
					}
				}
			}
			for _, loc := range []int64{12, 13} {
				if s.balance(s.shirt, loc) != 1 || s.count("SELECT count(*) FROM commerce.stock_movements WHERE owner_id=$1 AND location_id=$2 AND reason='return' AND reference_id=$3 AND delta=1", s.shirt, loc, ref(id)) != 1 {
					t.Errorf("warehouse %d was not restored exactly once", loc)
				}
			}
			if s.count(`SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=0`, line) != 1 ||
				s.count(`SELECT count(*) FROM commerce.order_return_lines WHERE line_id=$1 AND restocked_qty=1 AND received_qty=1+other_qty`, line) != 2 ||
				s.count(`SELECT sum(other_qty) FROM commerce.order_return_lines WHERE line_id=$1`, line) != waiting {
				t.Fatal("wrong remaining deduction or receipt disposition")
			}
			check(0, 0, 0)
		})
	}
}

// A correction temporarily releases its original shipment. It must not
// resurrect the cancelled backorder when recalculating that shipment's limit.
func TestShipmentCorrectionAfterBackorderCancellation(t *testing.T) {
	for _, restock := range []bool{true, false} {
		name := "without restock"
		if restock {
			name = "with restock"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s, id, line := mixedShipmentOrder(t, 3)
			loc := int64(12)
			in := ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}}
			first, err := s.svc.CreateShipment(ctx, s.actor, id, in)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}, Restock: restock, IdempotencyKey: uuid.NewString()}); err != nil {
				t.Fatal(err)
			}
			before := s.version(id)
			in.Items[0].Quantity = 2
			_, err = s.svc.UpdateShipment(ctx, s.actor, id, first.Shipments[0].ID, in)
			refused(t, err, 422, "location_mismatch")
			if s.version(id) != before {
				t.Fatal("rejected correction changed order version")
			}
			in.Items[0].Quantity = 1
			in.TrackingNumber = "new-tracking"
			if _, err = s.svc.UpdateShipment(ctx, s.actor, id, first.Shipments[0].ID, in); err != nil {
				t.Fatal(err)
			}
			loc = 13
			if _, err = s.svc.CreateShipment(ctx, s.actor, id, in); err != nil {
				t.Fatal(err)
			}
		})
	}
}
