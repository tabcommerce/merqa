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

// A line can balance in aggregate while crediting a cancellation from a
// different refund. Only 86 and later can classify the two postings.
func TestRefundSourceAcrossMigrations(t *testing.T) {
	for _, tc := range []struct {
		name           string
		start          int
		stepped, wrong bool
	}{
		{"85 direct wrong refund", 85, false, true},
		{"85 direct correct refund", 85, false, false},
		{"85 via 86 wrong refund", 85, true, true},
		{"85 via 86 correct refund", 85, true, false},
		{"84 before warehouse attribution wrong refund", 84, false, true},
		{"84 before warehouse attribution correct refund", 84, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, dir, _ := upgradeDB(t)
			t.Setenv("MIGRATIONS_DIR", through(t, dir, tc.start))
			up(t)
			run(t, db, `
 INSERT INTO commerce.orders(id,order_state,stock_state,currency,price_decimals,total_amount,refunded_total)
 VALUES(1,'processing','reduced','EUR',2,40,40);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(7);
 INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,total_net,total_tax,deducted_qty)
 VALUES(8,1,7,2,40,0,2);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder)
 VALUES(1,1,8,7,12,1,false),(1,2,8,7,13,1,false);
 WITH h AS (INSERT INTO commerce.order_fulfillments(order_id,location_id,created_at)
 VALUES(1,12,'2026-02-01') RETURNING id)
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
 SELECT 1,id,8,1,1 FROM h`)
			// In the valid history the first refund restocks the unshipped
			// item. In the invalid one only the second, shipped refund restocks.
			for i, restock := range []bool{!tc.wrong, tc.wrong} {
				if restock {
					if tc.start == 85 {
						holds(t, db, "old reservation credits the unshipped warehouse", `SELECT location_id=13 AND units=1 FROM commerce.reserve_refund_stock(1,8,1)`)
					}
					run(t, db, `INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id,created_at)
 VALUES(7,13,0,1,1,1,'order_refunded','order','1',DATE '2026-02-02'+$1::int)`, i)
					run(t, db, `UPDATE commerce.order_lines SET deducted_qty=1 WHERE id=8`)
				}
				run(t, db, `WITH r AS (
 INSERT INTO commerce.order_refunds(order_id,kind,amount,tax_amount,restocked,created_at)
 VALUES(1,'manual',20,0,$1,DATE '2026-02-02'+$2::int) RETURNING id)
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
 SELECT 1,id,8,1,20,0 FROM r`, restock, i)
			}
			before := commerceAudit(t, db, true)
			if tc.stepped {
				t.Setenv("MIGRATIONS_DIR", through(t, dir, 86))
				up(t)
			}
			t.Setenv("MIGRATIONS_DIR", dir)
			if tc.wrong {
				if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund preflight at version 86") {
					t.Fatalf("expected review before migration 87, got %v", err)
				}
				holds(t, db, "leave classified source clean", `SELECT version=86 AND NOT dirty AND to_regprocedure('commerce.refund_unit_split(bigint,bigint,integer)') IS NULL FROM schema_migrations`)
				checkRefundMismatch(t, db, 86, "")
			} else {
				up(t)
				if commerceAudit(t, db, true) != before {
					t.Fatal("upgrade changed commerce facts")
				}
			}
			holds(t, db, "preserve original deduction and warehouse evidence", `
 SELECT (SELECT deducted_qty=1 FROM commerce.order_lines WHERE id=8)
    AND (SELECT sum(refund_shipped)=0 AND sum(refund_unshipped)=1 AND min(location_id) FILTER(WHERE refund_unshipped=1)=13 FROM commerce.order_fulfillment_plans WHERE line_id=8)
    AND (SELECT count(*)=1 AND min(location_id)=13 AND sum(delta)=1 FROM commerce.stock_movements WHERE reference_id='1')`)
		})
	}
}
