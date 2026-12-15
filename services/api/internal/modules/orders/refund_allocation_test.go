package orders

import (
	"github.com/google/uuid"
	"testing"
)

func TestPartialRefundsAccumulateToPaid(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	s.paid(id)
	s.exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(91,'fixed','automatic','active',now(),'{"version":1}'),(92,'other','automatic','active',now(),'{"version":1}')`)
	s.exec(`INSERT INTO commerce.order_discount_allocations VALUES($1,91,5,0),($1,92,8,0)`, line)
	for i, amount := range []string{"23.80", "23.80", "5.94"} {
		in := RefundInput{Amount: amount, IdempotencyKey: uuid.NewString()}
		if i < 2 {
			in.Items = []RefundLine{{ID: line, Quantity: 1}}
		}
		if _, err := s.svc.Refund(t.Context(), s.actor, id, in); err != nil {
			t.Fatal(err)
		}
		var total int
		s.scan("SELECT sum(refunded_minor) FROM commerce.order_discount_allocations", nil, &total)
		if total != []int{6, 13, 13}[i] {
			t.Fatalf("after %d refunds, attributed %d", i+1, total)
		}
	}
	if _, err := s.svc.Refund(t.Context(), s.actor, id, RefundInput{Amount: "0.01", IdempotencyKey: uuid.NewString()}); err == nil || s.order(id).TotalRefunded != "53.54" {
		t.Fatal(err)
	}
}

func TestRefundRestocksZeroPriceGiftOnce(t *testing.T) {
	s := newShop(t)
	id, paid := s.shippedOrder()
	s.paid(id)
	var gift int64
	s.scan(`INSERT INTO commerce.order_lines(order_id,product_id,owner_id,quantity,unit_price,total_net,total_tax,deducted_qty)
		VALUES($1,$2,$2,1,0,0,0,1) RETURNING id`, []any{id, s.mug}, &gift)
	s.exec(`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder) VALUES($1,99,$2,$3,12,1,false)`, id, gift, s.mug)
	s.exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition) VALUES(91,'Gift','automatic','active',now(),'{"version":2}')`)
	s.exec(`INSERT INTO commerce.order_discount_allocations(order_line_id,discount_id,amount_minor,is_gift) VALUES($1,91,100,true)`, gift)
	before := s.balance(s.mug, 12)
	in := RefundInput{Amount: "23.80", Items: []RefundLine{{ID: paid, Quantity: 1}, {ID: gift, Quantity: 1}}, Restock: true, IdempotencyKey: uuid.NewString()}
	for range 2 {
		o, err := s.svc.Refund(t.Context(), s.actor, id, in)
		if err != nil || o.TotalRefunded != "23.80" || s.balance(s.mug, 12) != before+1 || s.count(`SELECT count(*) FROM commerce.order_lines WHERE id=$1 AND deducted_qty=0`, gift) != 1 {
			t.Fatalf("refund %v, gift stock %d, error %v", o, s.balance(s.mug, 12), err)
		}
	}
}
