package bootstrap

import (
	"strings"
	"testing"

	"tabcommerce.io/platform/schemaversion"
)

// Both commands requested a credit, but only the cancellation belongs to
// warehouse 13. The second refund must use the shipment at warehouse 12.
func TestRefundWarehouseEvidenceIsExclusive(t *testing.T) {
	const move = `INSERT INTO commerce.stock_movements(owner_id,location_id,before_balance,after_balance,owner_total,delta,reason,reference_kind,reference_id)
 VALUES(7,13,0,1,1,1,'order_refunded','order','1');`
	for _, state := range []string{"pending", "written off", "both pending"} {
		t.Run(state, func(t *testing.T) {
			db, dir, _ := upgradeDB(t)
			t.Setenv("MIGRATIONS_DIR", through(t, dir, 86))
			up(t)
			run(t, db, `
 INSERT INTO commerce.orders(id,order_state,stock_state,currency,price_decimals,total_amount,refunded_total)
 VALUES(1,'processing','reduced','EUR',2,40,40);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(7);
 INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,total_net,total_tax,deducted_qty)
 VALUES(8,1,7,2,40,0,1);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder,refund_unshipped,refund_shipped)
 VALUES(1,1,8,7,12,1,false,0,1),(1,2,8,7,13,1,false,1,0);
 WITH h AS (INSERT INTO commerce.order_fulfillments(order_id,location_id) VALUES(1,12) RETURNING id)
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
 SELECT 1,id,8,1,1 FROM h;
 INSERT INTO commerce.order_refunds(id,order_id,kind,amount,tax_amount,restocked)
 VALUES(3,1,'manual',20,0,true),(4,1,'manual',20,0,true);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,cancelled_qty,matched_return_qty)
 VALUES(1,3,8,1,20,0,1,0),(1,4,8,1,20,0,0,0);`+linkRefundCommands+`
 UPDATE commerce.order_refunds SET restocked=false WHERE id=4;`)
			if state == "both pending" {
				run(t, db, `UPDATE commerce.order_refunds SET restocked=false;
     UPDATE commerce.order_lines SET deducted_qty=2;
     INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
     SELECT 1,ledger_refund_id,8,7,13,1 FROM commerce.order_refunds WHERE id=3`)
			} else {
				run(t, db, move)
			}
			wrong := `UPDATE commerce.stock_restock_pending SET location_id=13`
			restore := `UPDATE commerce.stock_restock_pending SET location_id=12`
			if state == "written off" {
				run(t, db, `UPDATE commerce.order_lines SET deducted_qty=0;
     INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
     SELECT order_id,gen_random_uuid(),'order.operation','saved',jsonb_build_object(
       'action','refund-restock','command_id',ledger_refund_id,'decision','write_off',
       'lines','[{"line_id":8,"owner_id":7,"location_id":12,"quantity":1}]'::jsonb)
     FROM commerce.order_refunds WHERE id=4`)
				wrong = `UPDATE commerce.order_operation_receipts SET response=jsonb_set(response,'{lines,0,location_id}','13') WHERE action='order.operation'`
				restore = strings.Replace(wrong, "'13'", "'12'", 1)
			} else {
				run(t, db, `INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
     SELECT 1,ledger_refund_id,8,7,12,1 FROM commerce.order_refunds WHERE id=4`)
				if state == "both pending" {
					// Swap commands without perturbing either warehouse total.
					wrong = `UPDATE commerce.stock_restock_pending SET location_id=25-location_id`
					restore = wrong
				}
			}
			// Even a matching movement cannot authorize a warehouse credit on
			// another sale line with no refund.
			checkRefundMismatch(t, db, 86, `
 INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,total_net,total_tax,deducted_qty)
 VALUES(9,1,7,1,0,0,0);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder,refund_unshipped)
 VALUES(1,3,9,7,13,1,false,1);`+move)
			before := commerceAudit(t, db, true)
			run(t, db, wrong)
			checkRefundMismatch(t, db, 86, "")
			t.Setenv("MIGRATIONS_DIR", dir)
			if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund preflight") {
				t.Fatalf("expected refund review at clean 86, got %v", err)
			}
			holds(t, db, "stop before migration 87", `SELECT version=86 AND NOT dirty FROM schema_migrations`)
			run(t, db, restore)
			for _, version := range []int{87, schemaversion.Head} {
				t.Setenv("MIGRATIONS_DIR", through(t, dir, version))
				up(t)
				if commerceAudit(t, db, true) != before {
					t.Fatal("upgrade changed refund evidence")
				}
				checkRefundMismatch(t, db, version, wrong)
				if version == 87 {
					run(t, db, wrong)
					t.Setenv("MIGRATIONS_DIR", dir)
					if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund preflight at version 87") {
						t.Fatalf("expected refund review at clean 87, got %v", err)
					}
					holds(t, db, "stop before installing stock recovery guard", `SELECT version=87 AND NOT dirty FROM schema_migrations`)
					run(t, db, restore)
				}
				if state != "both pending" {
					checkRefundMismatch(t, db, version, "DELETE FROM commerce.stock_movements")
					checkRefundMismatch(t, db, version, move)
					checkRefundMismatch(t, db, version, wrong+"; UPDATE commerce.stock_movements SET location_id=12")
				}
			}
		})
	}
}

// Warehouse 12 contributes one of each type to the first command. The
// other two units share warehouse 13 and belong to different commands.
func TestMixedRefundWarehouseEvidence(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 86))
	up(t)
	run(t, db, `
 INSERT INTO commerce.orders(id,order_state,stock_state,currency,price_decimals,total_amount,refunded_total)
 VALUES(1,'processing','reduced','EUR',2,40,40);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(7);
 INSERT INTO commerce.order_lines(id,order_id,owner_id,quantity,total_net,total_tax,deducted_qty)
 VALUES(8,1,7,4,40,0,4);
 INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,owner_id,location_id,quantity,backorder,refund_unshipped,refund_shipped)
 VALUES(1,1,8,7,12,2,false,1,1),(1,2,8,7,13,2,false,1,1);
 WITH h AS (INSERT INTO commerce.order_fulfillments(order_id,location_id) VALUES(1,12),(1,13) RETURNING id)
 INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
 SELECT 1,id,8,1,1 FROM h;
 INSERT INTO commerce.order_refunds(id,order_id,kind,amount,tax_amount,restocked)
 VALUES(3,1,'manual',20,0,true),(4,1,'manual',20,0,true);
 INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,cancelled_qty,matched_return_qty)
 VALUES(1,3,8,3,20,0,2,0),(1,4,8,1,20,0,0,0);`+linkRefundCommands+`
 UPDATE commerce.payment_captures SET original_lines=jsonb_set(original_lines,'{8,quantity}','4');
 UPDATE commerce.payment_refunds SET lines=jsonb_set(lines,'{8,quantity}','3') WHERE woo_refund_id=3;
 UPDATE commerce.order_operation_receipts SET response=jsonb_set(response,'{Lines,0,Quantity}','3')
 WHERE response->>'Command'=(SELECT ledger_refund_id::text FROM commerce.order_refunds WHERE id=3);
 UPDATE commerce.order_refunds SET restocked=false;
 INSERT INTO commerce.stock_restock_pending(order_id,command_id,line_id,owner_id,location_id,quantity)
 SELECT 1,r.ledger_refund_id,8,7,x.loc,x.qty FROM commerce.order_refunds r
 JOIN (VALUES(3,12,2),(3,13,1),(4,13,1)) x(id,loc,qty) ON r.id=x.id`)
	before := commerceAudit(t, db, true)
	t.Setenv("MIGRATIONS_DIR", dir)
	up(t)
	if commerceAudit(t, db, true) != before {
		t.Fatal("upgrade changed mixed claim evidence")
	}
	holds(t, db, "mixed command with two source types and two warehouses", `SELECT commerce.valid_restock_sources(1)`)
}
