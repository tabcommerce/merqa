package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestRefundCreditsOnlyItsOwnDeduction(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		backorder, skipFirst bool
		credit               int64
	}{
		{"cancel backorder", true, false, 0},
		{"cancel physical unit", false, false, 13},
		{"refund shipped after non-restocking cancellation", false, true, 12},
		{"refund shipped after backorder cancellation", true, true, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			s.exec("UPDATE commerce.stock_balances SET quantity=1 WHERE owner_id=$1", s.shirt)
			s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
			if tc.backorder {
				s.exec("UPDATE commerce.products SET backorders='yes' WHERE id=$1", s.shirt)
				s.stock(s.shirt, 13, 0)
			} else {
				s.stock(s.shirt, 13, 1)
			}
			id, line := s.shippedOrder()
			s.paid(id)
			loc := int64(12)
			if _, err := s.svc.CreateShipment(t.Context(), s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}}); err != nil {
				t.Fatal(err)
			}
			refund := func(restock bool) {
				t.Helper()
				in := RefundInput{Amount: "23.80", Restock: restock, Items: []RefundLine{{ID: line, Quantity: 1}}, IdempotencyKey: uuid.NewString()}
				for range 2 {
					if _, err := s.svc.Refund(t.Context(), s.actor, id, in); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.skipFirst {
				refund(false)
			}
			refund(true)
			if s.count("SELECT count(*) FROM commerce.order_refunds WHERE order_id=$1 AND restocked", id) != s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded' AND owner_id=$1", s.shirt) {
				t.Fatal("restock status must reflect actual credits")
			}
			if s.count("SELECT count(*) FROM commerce.order_line_fulfillment WHERE line_id=$1 AND pending_qty=0 AND cancelled_qty=1 AND shipped_refund_qty=refunded_qty-1", line) != 1 {
				t.Fatal("wrong refund partition")
			}
			for _, location := range []int64{12, 13} {
				want := 0
				if tc.credit == location {
					want = 1
				}
				moves := s.count("SELECT count(*) FROM commerce.stock_movements WHERE reason='order_refunded' AND owner_id=$1 AND location_id=$2 AND delta=1", s.shirt, location)
				if got := s.balance(s.shirt, location); got != int64(want) || moves != want {
					t.Errorf("warehouse %d: balance=%d moves=%d want %d", location, got, moves, want)
				}
			}
			if tc.skipFirst {
				return
			}
			yes := true
			act := func(action, rid string) OperationOutcome {
				out, err := s.svc.Operate(t.Context(), s.actor, id, action, rid, OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, Quantity: 1, Restock: &yes}}})
				if err != nil || out.Status != "saved" {
					t.Fatal(action, out, err)
				}
				return out
			}
			act("return-receive", act("return-authorize", "").ReturnID)
			if s.balance(s.shirt, 12) != 1 || s.count("SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=0", line) != 1 {
				t.Fatal("shipped deduction must be released once on receipt")
			}
		})
	}
}
