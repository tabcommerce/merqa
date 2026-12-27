package bootstrap

import (
	"strings"
	"testing"
)

func TestUpgradeStopsBeforeInconsistentRefunds(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	run(t, db, `
 INSERT INTO commerce.orders(id,currency,price_decimals,total_amount,refunded_total) VALUES(1,'EUR',2,10,5);
 INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,refunded_qty,refunded_net,refunded_tax)
 VALUES(20,1,1,10,0,2,10,0);
 INSERT INTO commerce.order_refunds(id,order_id,lines,shipping_lines,amount,tax_amount)
 VALUES(10,1,'[{"line_id":20,"quantity":2,"net":"10","tax":"0"}]','[]',5,0)`)
	refuse := func() {
		t.Helper()
		if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund") {
			t.Fatalf("expected a refund preflight failure, got %v", err)
		}
	}
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
	refuse()
	holds(t, db, "legacy sources remain untouched", `
 SELECT version=59 AND NOT dirty AND to_regclass('commerce.product_media') IS NULL AND
 (SELECT lines->0->>'quantity'='2' FROM commerce.order_refunds WHERE id=10)
 FROM public.schema_migrations`)
	run(t, db, `
 UPDATE commerce.order_lines SET refunded_qty=1,refunded_net=5;
 UPDATE commerce.order_refunds SET lines='[{"line_id":20,"quantity":1,"net":"5","tax":"0"}]'`)
	up(t)
	run(t, db, "UPDATE commerce.orders SET refunded_total=4")
	t.Setenv("MIGRATIONS_DIR", dir)
	refuse()
	holds(t, db, "current allocation was not altered", `
 SELECT version=83 AND NOT dirty AND (SELECT quantity=1 FROM commerce.order_refund_allocations WHERE refund_id=10)
 FROM public.schema_migrations`)
	run(t, db, "UPDATE commerce.orders SET refunded_total=5")
	up(t)
}
