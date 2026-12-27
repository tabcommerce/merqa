package bootstrap

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSameOrderFulfillmentConstraints(t *testing.T) {
	db, _, _ := upgradeDB(t)
	up(t)
	run(t, db, `INSERT INTO commerce.orders(id) VALUES (101),(102);
 INSERT INTO commerce.order_lines(order_id,id,quantity) VALUES(101,501,2),(102,502,3);
 INSERT INTO commerce.order_returns(order_id) VALUES(102);
 INSERT INTO commerce.order_fulfillments(order_id) VALUES(102)`)
	for _, tc := range []struct{ sql, state string }{
		{`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,quantity) VALUES(102,1,501,1)`, "23503"},
		{`INSERT INTO commerce.order_fulfillment_plans(order_id,position,line_id,quantity) VALUES(102,2,502,-1)`, "23514"},
		{`INSERT INTO commerce.order_return_lines(order_id,return_id,line_id,authorized_qty) SELECT 102,id,501,1 FROM commerce.order_returns`, "23503"},
		{`INSERT INTO commerce.order_return_lines(order_id,return_id,line_id,authorized_qty) SELECT 101,id,501,1 FROM commerce.order_returns`, "23503"},
		{`INSERT INTO commerce.order_return_lines(order_id,return_id,line_id,authorized_qty,received_qty,restocked_qty) SELECT 102,id,502,1,1,2 FROM commerce.order_returns`, "23514"},
		{`INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,quantity,position) SELECT 102,id,501,1,1 FROM commerce.order_fulfillments`, "23503"},
	} {
		_, err := db.Exec(t.Context(), tc.sql)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != tc.state {
			t.Errorf("%s: expected %s, got %v", tc.sql, tc.state, err)
		}
	}
}

func TestStockIdentityMigrationPreservesERPReceipts(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 81))
	up(t)
	run(t, db, `INSERT INTO commerce.products(id,title,slug,product_kind,status,manage_stock) VALUES
    (810,'Shirt','shirt','simple','active',true),(811,'Hat','hat','variable','active',true);
 INSERT INTO commerce.product_variants(id,product_id,status,manage_stock) VALUES(812,811,'publish',false),(813,811,'publish',false);
 INSERT INTO commerce.stock_owners(owner_id) VALUES (810),(811);
 INSERT INTO commerce.stock_locations(location_id,rank,fulfills_online) VALUES(0,0,false);
 INSERT INTO commerce.stock_balances(owner_id,location_id,quantity) VALUES(810,0,17),(811,0,5);
 INSERT INTO commerce.inventory_operation_receipts(request_id,action,target_id,status,intent_digest,resource_id,expires_at)
 VALUES ('52000000-0000-4000-8000-000000000001','stock.set_total',810,'applied',
    sha256('52000000-0000-4000-8000-000000000002/810/0/17'),810,now()-interval '1 day');
 INSERT INTO commerce.stock_movements(owner_id,location_id,delta,reason) VALUES(810,0,17,'adjustment'),(999,0,3,'opening');
 INSERT INTO commerce.stock_commands(command_id,owner_id,location_id,expected_version,expected_stock,delta,digest,state)
 VALUES(gen_random_uuid(),810,0,gen_random_uuid(),0,17,sha256('count'),'applied')`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 82))
	up(t)
	holds(t, db, "existing ERP receipt, movement and command retain the live inventory identity", `
 SELECT r.inventory_id=o.inventory_id AND m.inventory_id=o.inventory_id AND c.inventory_id=o.inventory_id
 AND r.intent_digest=sha256('52000000-0000-4000-8000-000000000002/810/0/17') AND r.status='applied' AND r.resource_id=810
 FROM commerce.inventory_operation_receipts r JOIN commerce.stock_owners o ON o.owner_id=r.target_id
 JOIN commerce.stock_movements m USING(owner_id) JOIN commerce.stock_commands c USING(owner_id)
 WHERE r.request_id='52000000-0000-4000-8000-000000000001'`)
	holds(t, db, "two inherited variants resolve to one physical identity", `
 SELECT count(*)=2 AND count(DISTINCT inventory_id)=1 AND bool_and(owner_id=811)
 FROM commerce.sale_inventory WHERE variant_id IN (812,813)`)
	run(t, db, `DELETE FROM commerce.products WHERE id=810;
 INSERT INTO commerce.products(id,title,slug,product_kind,status,manage_stock) VALUES(810,'Gloves','gloves','simple','active',true);
 INSERT INTO commerce.stock_owners(owner_id) VALUES(810),(999)`)
	holds(t, db, "a reused number cannot adopt a retired receipt or its stock", `
 SELECT i.retired_at IS NOT NULL AND r.inventory_id<>o.inventory_id AND NOT EXISTS(SELECT FROM commerce.stock_balances WHERE owner_id=810)
 FROM commerce.inventory_operation_receipts r JOIN commerce.stock_identities i ON i.inventory_id=r.inventory_id
 JOIN commerce.stock_owners o ON o.owner_id=r.target_id WHERE r.target_id=810`)
	holds(t, db, "orphaned history cannot become the new owner’s ledger", `
 SELECT count(*)=2 AND bool_and(m.inventory_id<>o.inventory_id AND i.retired_at IS NOT NULL)
 FROM commerce.stock_movements m JOIN commerce.stock_owners o USING(owner_id)
 JOIN commerce.stock_identities i ON i.inventory_id=m.inventory_id`)
}
