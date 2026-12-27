package bootstrap

import (
	"strings"
	"testing"
)

func TestUpgradeManualRefundTaxRates(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 59))
	up(t)
	run(t, db, `
		INSERT INTO commerce.orders(id,order_state,currency,price_decimals,total_amount,refunded_total)
		VALUES(1,'processing','EUR',2,53.54,26.77);
		INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,taxes_by_rate,refunded_qty,refunded_net,refunded_tax)
		VALUES(8,1,2,40,7.60,'[{"rate_id":9,"total":"7.60"}]',1,20,3.80);
		INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax,taxes_by_rate,refunded_total,refunded_tax)
		VALUES(3,1,4.99,0.95,'{"9":"0.95"}',2.49,0.48);
		INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind,lines,shipping_lines)
		VALUES(11,1,26.77,4.28,'manual','[{"line_id":8,"quantity":1,"net":"20","tax":"3.80"}]',
			'[{"line_id":3,"net":"2.49","tax":"0.48"}]')`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
	up(t)
	holds(t, db, "legacy migration retained only total tax", `
		SELECT count(*)=2 AND bool_and(taxes_by_rate='{}') FROM commerce.order_refund_allocations`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 84))
	up(t)
	holds(t, db, "historical item and delivery use the order's rate", `
		SELECT count(*)=2 AND bool_and(taxes_by_rate=jsonb_build_object('9',tax)) AND sum(tax)=4.28
		FROM commerce.order_refund_allocations`)
	run(t, db, `DO $$ BEGIN
		BEGIN UPDATE commerce.order_refund_allocations SET taxes_by_rate='{}';
			RAISE EXCEPTION 'rewrote posted tax'; EXCEPTION WHEN check_violation THEN NULL; END;
	END $$`)
}

func TestAmbiguousManualRefundTaxRequiresReview(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
	up(t)
	run(t, db, `
		INSERT INTO commerce.orders(id,order_state,currency,price_decimals,total_amount,refunded_total)
		VALUES(1,'processing','EUR',2,40.03,20.02);
		INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,taxes_by_rate)
		VALUES(8,1,2,40,0.03,'[{"rate_id":8,"total":"0.015"},{"rate_id":7,"total":"0.015"}]');
		INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind) VALUES(11,1,20.02,0.02,'manual');
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax) VALUES(1,11,8,1,20,0.02)`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 84))
	if err := Run([]string{"up"}); err == nil || !strings.Contains(err.Error(), "refund") {
		t.Fatalf("partial refund under multiple rates should require review: %v", err)
	}
	holds(t, db, "no guess, no dirty marker", `
		SELECT version=83 AND NOT dirty AND (SELECT taxes_by_rate='{}' FROM commerce.order_refund_allocations)
		FROM schema_migrations`)
}

func TestRefundTaxUpgradePreservesEvidenceAndDistributesFullTax(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
	up(t)
	run(t, db, `
		INSERT INTO commerce.orders(id,order_state,currency,price_decimals,total_amount,refunded_total)
		VALUES(1,'completed','EUR',2,51.03,51.03);
		INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,taxes_by_rate) VALUES
			(8,1,1,10,0.03,'[{"rate_id":8,"total":"0.015"},{"rate_id":7,"total":"0.015"}]'),
			(9,1,1,10,0.01,'[]'),
			(11,1,1,10,0.951,'[{"rate_id":5,"total":"0.951"}]'),
			(10,1,1,10,0.02,'[{"rate_id":7,"total":"0.01"},{"rate_id":8,"total":"0.01"}]');
		INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax,taxes_by_rate)
		VALUES(3,1,10,0.01,'{"11":"0.005","2":"0.005"}');
		INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind) VALUES(11,1,51.03,1.021,'manual');
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,taxes_by_rate)
		VALUES(1,11,11,1,10,0.951,'{}'),(1,11,8,1,10,0.03,'{}'),(1,11,9,1,10,0.01,'{}'),(1,11,10,1,10,0.02,'{"7":"0.01","8":"0.01"}');
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,shipping_id,net,tax)
		VALUES(1,11,3,10,0.01)`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 84))
	up(t)
	const expected = `
		SELECT count(*)=5 AND bool_and(taxes_by_rate=CASE
			WHEN line_id=8 THEN '{"7":0.02,"8":0.01}'::jsonb
			WHEN line_id=9 THEN '{}'
			WHEN line_id=11 THEN '{"5":0.951}'
			WHEN line_id=10 THEN '{"7":"0.01","8":"0.01"}'
			WHEN shipping_id=3 THEN '{"2":0.01,"11":0}' END)
		FROM commerce.order_refund_allocations`
	holds(t, db, "numeric ties, original totals and explicit evidence", expected)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	holds(t, db, "downgrade never clears recorded rates", expected)
	up(t)
	holds(t, db, "reapplying does not reallocate known rates", expected)
}
