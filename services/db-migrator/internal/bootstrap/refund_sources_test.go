package bootstrap

import (
	"strings"
	"testing"
)

func TestRefundSourceUpgrade(t *testing.T) {
	for _, sample := range []string{"cancel backorder", "credited shipment", "wrong refund", "open return"} {
		t.Run(sample, func(t *testing.T) {
			db, dir, _ := upgradeDB(t)
			t.Setenv("MIGRATIONS_DIR", through(t, dir, 86))
			up(t)
			run(t, db, `
 INSERT INTO commerce.orders(id,currency,price_decimals,total_amount,refunded_total) VALUES(1,'EUR',2,40,20);
 INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,deducted_qty) VALUES(8,1,2,40,0,1);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
 VALUES(1,1,8,10,12,1,false),(1,2,8,10,13,1,true);
 INSERT INTO commerce.order_fulfillments(order_id,location_id) VALUES(1,12);
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
 SELECT 1,id,8,1,1 FROM commerce.order_fulfillments;
 INSERT INTO commerce.order_refunds(id,order_id,kind,amount,tax_amount,restocked) VALUES(3,1,'manual',20,0,false);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,3,8,1,20,0)`)
			switch sample {
			case "credited shipment":
				run(t, db, "UPDATE commerce.order_fulfillment_plans SET refund_shipped=1 WHERE position=1; UPDATE commerce.order_refunds SET restocked=true")
			case "wrong refund", "open return":
				run(t, db, `UPDATE commerce.orders SET refunded_total=40;
  INSERT INTO commerce.order_refunds(id,order_id,kind,amount,tax_amount,restocked) VALUES(4,1,'manual',20,0,true);
  INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,4,8,1,20,0)`)
				if sample == "wrong refund" {
					run(t, db, "UPDATE commerce.order_fulfillment_plans SET backorder=false,refund_unshipped=1 WHERE position=2")
				} else {
					run(t, db, `WITH r AS (INSERT INTO commerce.order_returns(order_id,status) VALUES(1,'authorized') RETURNING id)
    INSERT INTO commerce.order_return_lines(order_id,return_id,fulfillment_id,line_id,authorized_qty,received_qty)
    SELECT 1,r.id,h.id,8,1,0 FROM r CROSS JOIN commerce.order_fulfillments h`)
				}
			}
			t.Setenv("MIGRATIONS_DIR", dir)
			if sample == "cancel backorder" {
				up(t)
				commerceAudit(t, db, true)
				holds(t, db, "uncredited shipment", "SELECT cancelled_qty=1 AND shipped_refund_qty=0 FROM commerce.order_line_fulfillment")
				return
			}
			checkRefundMismatch(t, db, 86, "")
			if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund preflight") {
				t.Fatalf("expected refund review, got %v", err)
			}
			holds(t, db, "preflight leaves original clean", "SELECT version=86 AND NOT dirty FROM schema_migrations")
		})
	}
}
