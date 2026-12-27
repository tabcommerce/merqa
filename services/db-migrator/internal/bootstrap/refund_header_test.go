package bootstrap

import (
	"strings"
	"testing"
)

func TestRefundHeaderTaxUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tax    any
		review bool
	}{
		{"missing tax", nil, true},
		{"zero tax", "0", true},
		{"different below currency scale", "3.800001", true},
		{"matches", "3.80", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, dir, _ := upgradeDB(t)
			t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
			up(t)
			run(t, db, `
INSERT INTO commerce.orders(id,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount,tax_total,refunded_total)
VALUES(1,'processing','EUR',2,'EUR',2,'1',47.60,7.60,23.80);
INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,taxes_by_rate)
VALUES(8,1,2,40,7.60,'[{"rate_id":9,"total":"7.60"}]')`)
			run(t, db, `INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind)
VALUES(11,1,23.80,$1::text::numeric,'manual')`, tc.tax)
			run(t, db, `INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,taxes_by_rate)
VALUES(1,11,8,1,20,3.80,'{"9":3.80}')`)
			t.Setenv("MIGRATIONS_DIR", dir)
			if tc.review {
				checkRefundMismatch(t, db, 83, "")
				if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund preflight") {
					t.Fatalf("expected preflight refusal: %v", err)
				}
				holds(t, db, "preserve original receipt before any migration", `
SELECT version=83 AND NOT dirty AND (SELECT tax_amount IS NOT DISTINCT FROM $1::text::numeric FROM commerce.order_refunds)
FROM schema_migrations`, tc.tax)
				return
			}
			commerceAudit(t, db, true)
			up(t)
			commerceAudit(t, db, true)
			holds(t, db, "remaining tax and net returns", `
SELECT o.shop_tax_minor-r.shop_tax_minor=380 AND o.shop_refunded_minor-r.shop_tax_minor=2000
FROM commerce.orders o JOIN commerce.order_refunds r ON r.order_id=o.id`)
		})
	}
}

func TestRefundHeaderTaxLegacy(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	// Only the legacy payment projection can lack a nonzero tax header.
	run(t, db, projectedRefund)
	commerceAudit(t, db, true)
	checkRefundMismatch(t, db, 59, `UPDATE commerce.order_refunds SET tax_amount=0`)
	run(t, db, `
INSERT INTO commerce.orders(id,currency,price_decimals,total_amount,refunded_total) VALUES(2,'EUR',2,20,15);
INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax,refunded_total,refunded_tax) VALUES(3,2,10,0.951,10,0.951);
INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind,lines,shipping_lines)
VALUES(11,2,15,0.951,'manual','[]','[{"line_id":3,"net":"10","tax":"0.951"}]');`)
	commerceAudit(t, db, true)
	checkRefundMismatch(t, db, 59, `UPDATE commerce.order_refunds SET tax_amount=0.95 WHERE id=11`)
	checkRefundMismatch(t, db, 59, `UPDATE commerce.order_refunds SET tax_amount=NULL WHERE id=11`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 76))
	up(t)
	commerceAudit(t, db, true)
	checkRefundMismatch(t, db, 76, `UPDATE commerce.order_refunds SET tax_amount=NULL WHERE id=10`)
	checkRefundMismatch(t, db, 76, `
UPDATE commerce.orders SET refunded_total=16 WHERE id=2;
UPDATE commerce.order_refunds SET tax_amount=0.941 WHERE id=11;
INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind) VALUES(12,2,1,0.01,'manual')`)
}

func TestRefundHeaderTaxFrozen(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
	up(t)
	// The order and each line round independently. The second receipt gets
	// zero tax in shop units, but the new shipping line still gets one.
	run(t, db, `
INSERT INTO commerce.orders(id,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount,tax_total,refunded_total)
VALUES(1,'CAD',2,'USD',2,'2',20,0.02,15);
INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax) VALUES(8,1,1,10,0.01);
INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax) VALUES(8,1,5,0.01);
INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind,created_at)
VALUES(11,1,10.01,0.01,'manual','2026-05-02'),(12,1,4.99,0.01,'manual','2026-05-01');
INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,shipping_id,quantity,net,tax)
VALUES(1,11,8,NULL,1,10,0.01),(1,12,NULL,8,0,4,0.01);`)
	commerceAudit(t, db, true)
	holds(t, db, "separate cumulative rounding", `
SELECT array_agg(r.shop_tax_minor ORDER BY r.id)=ARRAY[1,0]::bigint[] AND sum(a.shop_tax_minor)=2
FROM commerce.order_refunds r JOIN commerce.order_refund_allocations a ON a.refund_id=r.id`)
	// Simulate damaged frozen evidence in an isolated transaction only.
	const header = `ALTER TABLE commerce.order_refunds DISABLE TRIGGER post_refund_money; `
	checkRefundMismatch(t, db, 83, header+`UPDATE commerce.order_refunds SET shop_tax_minor=1-shop_tax_minor`)
	checkRefundMismatch(t, db, 83, header+`UPDATE commerce.order_refunds SET shop_tax_minor=NULL WHERE id=12`)
	checkRefundMismatch(t, db, 83, `ALTER TABLE commerce.order_refund_allocations DISABLE TRIGGER post_refund_money;
UPDATE commerce.order_refund_allocations SET shop_tax_minor=0 WHERE shipping_id=8`)
}
