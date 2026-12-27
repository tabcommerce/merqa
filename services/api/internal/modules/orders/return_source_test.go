package orders

import (
	"testing"

	"github.com/google/uuid"
)

// Two units ship together from 12. A backorder has no deduction, even
// when another warehouse still holds stock for the same order line.
func TestReturnConsumesOnlySourceDeductions(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		first, second, refunded int
		split                   bool
	}{
		{"mixed stock", 1, 1, 0, false},
		{"mixed stock in batches", 1, 1, 0, true},
		{"fully stocked", 2, 1, 0, false},
		{"single stocked warehouse", 1, 0, 0, false},
		{"prior shipped credit", 2, 1, 1, true},
	} {
		for _, restock := range []bool{true, false} {
			action := "damaged"
			if restock {
				action = "restock"
			}
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				ctx := t.Context()
				s := newShop(t)
				s.exec("UPDATE commerce.products SET backorders='yes' WHERE id=$1", s.shirt)
				s.exec("UPDATE commerce.stock_balances SET quantity=$2 WHERE owner_id=$1", s.shirt, tc.first)
				s.exec("INSERT INTO commerce.stock_locations(location_id,rank,country_code) VALUES(13,2,'DE')")
				s.stock(s.shirt, 13, int64(tc.second))
				id := s.place(ManualLine{ProductID: s.shirt, Quantity: 3 + tc.refunded})
				s.paid(id)
				line := s.order(id).LineItems[0].ID
				ship := func(loc int64, n int) int64 {
					t.Helper()
					o, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{LocationID: &loc, Items: []ShipmentItem{{LineItemID: line, Quantity: n}}})
					if err != nil {
						t.Fatal(err)
					}
					for _, sh := range o.Shipments {
						if sh.LocationID != nil && *sh.LocationID == loc {
							return sh.ID
						}
					}
					t.Fatalf("no shipment at %d", loc)
					return 0
				}
				first := ship(12, 2+tc.refunded)
				var second int64
				if tc.refunded > 0 {
					second = ship(13, 1)
					_, err := s.svc.Refund(ctx, s.actor, id, RefundInput{Amount: "23.80", Restock: true, Items: []RefundLine{{ID: line, Quantity: 1}}, IdempotencyKey: uuid.NewString()})
					if err != nil || s.balance(s.shirt, 12) != 1 {
						t.Fatalf("expected a shipped refund at 12: %v", err)
					}
				}
				check := func(deducted, credit12, credit13 int) {
					t.Helper()
					if n := s.count("SELECT deducted_qty FROM commerce.order_lines WHERE id=$1", line); n != deducted {
						t.Errorf("deducted %d, want %d", n, deducted)
					}
					for loc, qty := range map[int64]int{12: credit12, 13: credit13} {
						expected := qty
						if loc == 12 {
							expected += tc.refunded
						}
						if n := s.balance(s.shirt, loc); n != int64(expected) {
							t.Errorf("warehouse %d balance %d, want %d", loc, n, expected)
						}
						var rows, delta int
						s.scan("SELECT count(*),coalesce(sum(delta),0) FROM commerce.stock_movements WHERE owner_id=$1 AND location_id=$2 AND reference_id=$3 AND reason='return'", []any{s.shirt, loc, ref(id)}, &rows, &delta)
						if rows != min(qty, 1) || delta != qty {
							t.Errorf("warehouse %d return movements %d delta %d, want %d unit(s) once", loc, rows, delta, qty)
						}
					}
				}
				authorize := func(shipment int64, n int) string {
					t.Helper()
					out, err := s.svc.Operate(ctx, s.actor, id, "return-authorize", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Size", Lines: []OperationLine{{ID: line, ShipmentID: shipment, Quantity: n}}})
					if err != nil || out.ReturnID == "" {
						t.Fatal(out, err)
					}
					return out.ReturnID
				}
				receive := func(rid string, batch int, credit bool, want ReturnDisposition) {
					t.Helper()
					in := OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Lines: []OperationLine{{ID: line, Quantity: want.Received, Restock: &credit}}}
					for range 2 {
						out, err := s.svc.Operate(ctx, s.actor, id, "return-receive", rid, in)
						if err != nil || out.Status != "saved" {
							t.Fatalf("receipt %d: %+v %v", batch, out, err)
						}
					}
					ops, err := s.svc.Operations(ctx, s.actor.StoreID, id)
					if err != nil {
						t.Fatal(err)
					}
					for _, ret := range ops.Returns {
						if ret.ID != rid {
							continue
						}
						if len(ret.Receipts) != batch {
							t.Fatalf("receipt replay changed count: %+v", ret)
						}
						for _, receipt := range ret.Receipts {
							if receipt.Key == in.Key {
								if len(receipt.Dispositions) != 1 || receipt.Dispositions[0] != want {
									t.Errorf("receipt %d: %+v, want %+v", batch, receipt.Dispositions, want)
								}
								return
							}
						}
					}
					t.Fatal("missing receipt")
				}
				physical := tc.first - tc.refunded
				check(physical+tc.second, 0, 0)
				rid := authorize(first, 2)
				want := ReturnDisposition{ID: line, ShipmentID: first, Received: 2, Other: 2 - physical}
				if restock {
					want.Restocked = physical
					want.LocationID = 12
				} else {
					want.Damaged = physical
				}
				if tc.split {
					want.Received = 1
					want.Other = 0
				}
				receive(rid, 1, restock, want)
				check(tc.second, want.Restocked, 0)
				if tc.split {
					receive(rid, 2, restock, ReturnDisposition{ID: line, ShipmentID: first, Received: 1, Other: 1})
					check(tc.second, want.Restocked, 0)
				}
				if s.count(`SELECT count(*) FROM commerce.order_return_lines l JOIN commerce.order_returns r ON r.id=l.return_id
      WHERE l.return_id=$1 AND l.line_id=$2 AND r.status='received' AND l.received_qty=2
        AND l.restocked_qty=$3 AND l.damaged_qty=$4 AND l.other_qty=$5`, uuid.MustParse(rid), line, want.Restocked, want.Damaged, 2-physical) != 1 {
					t.Error("stored receipt totals disagree with the source warehouse deductions")
				}
				if tc.second == 0 {
					return
				}
				if second == 0 {
					second = ship(13, 1)
				}
				receive(authorize(second, 1), 1, true, ReturnDisposition{ID: line, ShipmentID: second, LocationID: 13, Received: 1, Restocked: 1})
				check(0, want.Restocked, 1)
			})
		}
	}
}

// A lost line deduction must not turn a tracked return into a successful
// non-stock receipt. Both decisions must leave the authorization retryable.
func TestReturnRejectsInconsistentDeductions(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	s.paid(id)
	ctx := t.Context()
	if _, err := s.svc.CreateShipment(ctx, s.actor, id, ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 2}}}); err != nil {
		t.Fatal(err)
	}
	auth, err := s.svc.Operate(ctx, s.actor, id, "return-authorize", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id), Reason: "Inspect", Lines: []OperationLine{{ID: line, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	before := s.version(id)
	for _, deducted := range []int{0, 1} {
		s.exec("UPDATE commerce.order_lines SET deducted_qty=$2 WHERE id=$1", line, deducted)
		for _, credit := range []bool{true, false} {
			_, err := s.svc.Operate(ctx, s.actor, id, "return-receive", auth.ReturnID, OperationInput{Key: uuid.NewString(), ExpectedVersion: before, Lines: []OperationLine{{ID: line, Quantity: 1, Restock: &credit}}})
			refused(t, err, 409, "stock_unavailable")
		}
	}
	if s.version(id) != before || s.balance(s.shirt, 12) != 6 || s.count("SELECT count(*) FROM commerce.order_return_lines WHERE line_id=$1 AND received_qty=0", line) != 1 {
		t.Fatal("inconsistent source consumed a receipt")
	}
}
