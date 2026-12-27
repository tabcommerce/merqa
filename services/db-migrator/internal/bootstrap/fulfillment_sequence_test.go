package bootstrap

import (
	"strings"
	"testing"
)

func TestRefundFulfillmentUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name             string
		refundDay        int
		evidence, reject bool
		matched          int
	}{
		{"refund before shipment", 1, false, false, 0},
		{"refund after receipt", 6, false, false, 1},
		{"partial history with receipt", 4, true, false, 1},
		{"ambiguous receipt", 4, false, true, 0},
		{"already shipped cancelled unit", 1, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, dir, _ := upgradeDB(t)
			t.Setenv("MIGRATIONS_DIR", through(t, dir, 85))
			up(t)
			run(t, db, `
 INSERT INTO commerce.orders(id,order_state,currency,price_decimals,total_amount,refunded_total)
 VALUES(1,'processing','EUR',2,40,20);
 INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax) VALUES (8,1,2,40,0);
 INSERT INTO commerce.order_fulfillments(id,order_id,created_at) VALUES ('00000000-0000-0000-0000-000000000011',1,'2026-06-02');
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
 SELECT 1,id,8,1,1 FROM commerce.order_fulfillments;
 INSERT INTO commerce.order_returns(id,order_id,status,created_at,updated_at)
 VALUES ('00000000-0000-0000-0000-000000000012',1,'received','2026-06-02','2026-06-05');
 INSERT INTO commerce.order_return_lines(order_id,return_id,fulfillment_id,line_id,authorized_qty,received_qty,other_qty)
 SELECT 1,r.id,h.id,8,1,1,1 FROM commerce.order_returns r JOIN commerce.order_fulfillments h USING(order_id);
 INSERT INTO commerce.order_refunds(id,order_id,kind,amount,restocked) VALUES(3,1,'manual',20,false);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,3,8,1,20,0)`)
			run(t, db, `UPDATE commerce.order_refunds SET created_at=DATE '2026-05-31'+$1::int`, tc.refundDay)
			if tc.evidence {
				run(t, db, `INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response,created_at)
 VALUES(1,gen_random_uuid(),'order.operation','saved',
 '{"action":"return-receive","outcome":{"return_id":"00000000-0000-0000-0000-000000000012"},"receipt":{"lines":[{"id":8,"quantity":1}]}}','2026-06-03')`)
			}
			if tc.reject && tc.refundDay == 1 {
				run(t, db, "UPDATE commerce.order_fulfillment_lines SET quantity=2")
			}
			t.Setenv("MIGRATIONS_DIR", through(t, dir, 86))
			if tc.reject {
				if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund fulfillment") {
					t.Fatalf("expected fulfillment review, got %v", err)
				}
				holds(t, db, "no partial replay", `SELECT to_regclass('commerce.order_line_fulfillment') IS NULL`)
				return
			}
			up(t)
			holds(t, db, "refund keeps original effect", `SELECT matched_return_qty=$1 AND cancelled_qty=1-$1 AND pending_qty=$1 AND shipped_refund_qty=0 FROM commerce.order_line_fulfillment WHERE line_id=8`, tc.matched)
		})
	}
}
