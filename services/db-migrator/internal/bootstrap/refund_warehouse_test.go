package bootstrap

import (
	"strings"
	"testing"
)

func TestRefundWarehouseUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shipment int
		before   bool
		reject   bool
	}{
		{"restocked before shipping elsewhere", 12, false, false},
		{"shipped before credit", 13, true, false},
		{"shipped from credited warehouse", 13, false, true},
		{"missing movement", 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, dir, _ := upgradeDB(t)
			t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
			up(t)
			run(t, db, `
   INSERT INTO commerce.orders(id,order_state,stock_state,currency,price_decimals,total_amount,refunded_total)
     VALUES(1,'processing','reduced','EUR',2,40,20);
   INSERT INTO commerce.stock_owners(owner_id) VALUES (7);
   INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,deducted_qty,total_net,total_tax)
     VALUES (8,1,7,2,1,40,0);
   INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
     VALUES(1,1,8,7,12,1,false),(1,2,8,7,13,1,false);
   INSERT INTO commerce.order_refunds(order_id,id,kind,amount,restocked) VALUES(1,5,'manual',20,true);
   INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,5,8,1,20,0)`)
			if tc.shipment > 0 {
				run(t, db, `INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id,created_at)
       VALUES(7,13,0,1,1,1,'order_refunded','order','1','2026-06-02')`)
				run(t, db, `WITH s AS (INSERT INTO commerce.order_fulfillments(order_id,location_id,created_at)
       VALUES(1,$1,CASE WHEN $2 THEN '2026-06-01'::timestamptz ELSE '2026-06-03'::timestamptz END) RETURNING id)
       INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
       SELECT 1,id,8,1,1 FROM s`, tc.shipment, tc.before)
			}
			t.Setenv("MIGRATIONS_DIR", through(t, dir, 85))
			if tc.reject {
				if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund warehouse") {
					t.Fatalf("expected warehouse review, got %v", err)
				}
				holds(t, db, "no partial warehouse reservations", `SELECT NOT EXISTS (SELECT FROM information_schema.columns WHERE table_schema='commerce' AND table_name='order_fulfillment_plans' AND column_name='refund_unshipped')`)
				return
			}
			up(t)
			holds(t, db, "only the original warehouse was credited", `SELECT count(*)=2 AND bool_and(
     refund_unshipped=CASE WHEN location_id=13 AND NOT $1 THEN 1 ELSE 0 END AND
     refund_shipped=CASE WHEN location_id=13 AND $1 THEN 1 ELSE 0 END)
   FROM commerce.order_fulfillment_plans`, tc.before)
		})
	}
}
