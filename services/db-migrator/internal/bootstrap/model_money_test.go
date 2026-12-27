package bootstrap

import "testing"

func TestFrozenComponentMoney(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 82))
	up(t)
	run(t, db, `
		INSERT INTO commerce.orders(id,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount,shipping_total,tax_total,discount_total)
		VALUES (1,'completed','CAD',2,'USD',2,'2',10,1.01,0.01,0.30),
		       (2,'completed','EUR',2,NULL,NULL,'0',10,1.01,0.01,0.30);
		UPDATE commerce.orders SET refunded_total=CASE WHEN id=1 THEN 0.02 ELSE 0.01 END;
		INSERT INTO commerce.order_lines(id,order_id,quantity,unit_price,total_net,total_tax) VALUES(8,1,1,5.01,4.01,0.01),(9,2,1,5.01,4.01,0.01);
		INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax) VALUES(3,1,1.01,0.01);
		INSERT INTO commerce.order_discounts(order_id,discount_amount,discount_tax) VALUES(1,0.30,0.01);
		INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount) VALUES(11,1,0.01,0),(12,1,0.01,0),(13,2,0.01,0);
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,net,tax) VALUES (1,11,8,0.01,0),(1,12,8,0.01,0),(2,13,9,0.01,0)`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 83))
	up(t)
	holds(t, db, "half-unit ties match the exact checkout conversion at every supported scale", `
		SELECT commerce.shop_minor(0.01,2,'2')=1 AND commerce.shop_minor(0.01,2,'2.000000000001')=0
		  AND commerce.shop_minor(1,3,'8')=125 AND commerce.shop_minor(0.4999,0,'1')=0
		  AND commerce.shop_minor(0.005000,2,'1')=1 AND commerce.shop_minor(12345,-2,'1')=123
		  AND commerce.shop_minor(0.00005,4,'1')=1 AND commerce.shop_minor(0.000001,6,'1')=1`)
	holds(t, db, "historical rows cannot inherit the current shop currency", `
		SELECT o.shop_total_minor IS NULL AND o.shop_tax_minor IS NULL AND l.shop_total_net_minor IS NULL
		AND r.shop_amount_minor IS NULL AND a.shop_net_minor IS NULL AND a.net=0.01
		FROM commerce.orders o JOIN commerce.order_lines l ON l.order_id=o.id
		JOIN commerce.order_refunds r ON r.order_id=o.id JOIN commerce.order_refund_allocations a ON a.refund_id=r.id WHERE o.id=2`)
	holds(t, db, "order, merchandise, shipping, discount and tax use the same frozen rate", `
		SELECT o.shop_total_minor=500 AND o.shop_shipping_minor=51 AND o.shop_tax_minor=1 AND o.shop_discount_minor=15
		AND l.shop_unit_price_minor=251 AND l.shop_total_net_minor=201 AND l.shop_total_tax_minor=1
		AND s.shop_amount_minor=51 AND s.shop_tax_minor=1 AND d.shop_discount_minor=15 AND d.shop_discount_tax_minor=1
		FROM commerce.orders o JOIN commerce.order_lines l ON l.order_id=o.id
		JOIN commerce.order_shipping_lines s ON s.order_id=o.id JOIN commerce.order_discounts d ON d.order_id=o.id WHERE o.id=1`)
	run(t, db, `
		INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,created_at)
		VALUES(14,1,0.01,0,'2020-01-01'),(15,1,3.98,0,'2020-01-02');
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,net,tax)
		VALUES(1,14,8,0.01,0),(1,15,8,3.98,0);
		UPDATE commerce.orders SET refunded_total=4.01 WHERE id=1`)
	holds(t, db, "cumulative differences leave the earlier postings intact", `
		SELECT array_agg(r.shop_amount_minor ORDER BY r.id)=ARRAY[1,0,1,199]::bigint[]
		AND array_agg(a.shop_net_minor ORDER BY r.id)=ARRAY[1,0,1,199]::bigint[]
		FROM commerce.order_refunds r JOIN commerce.order_refund_allocations a ON a.refund_id=r.id WHERE r.order_id=1`)
	run(t, db, `
		INSERT INTO commerce.orders(id,order_state,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount)
		VALUES(3,'checkout-draft','USD',2,'USD',2,'1',2);
		UPDATE commerce.orders SET order_state='processing',currency='JPY',price_decimals=0,shop_currency='JPY',shop_price_decimals=0,
			total_amount=314,shop_total_minor=314,refunded_total=120 WHERE id=3;
		INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax) VALUES(4,3,110,10);
		INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount) VALUES(16,3,120,10);
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,shipping_id,net,tax) VALUES(3,16,4,110,10)`)
	holds(t, db, "draft replacement freezes its new units including shipping refunds", `
		SELECT o.shop_total_minor=314 AND s.shop_amount_minor=a.shop_net_minor AND a.shop_tax_minor=10
		FROM commerce.orders o JOIN commerce.order_shipping_lines s ON s.order_id=o.id
		JOIN commerce.order_refund_allocations a ON a.shipping_id=s.id WHERE o.id=3`)
	run(t, db, `DO $$ BEGIN
		BEGIN UPDATE commerce.order_refunds SET amount=0.02 WHERE id=11;
			RAISE EXCEPTION 'rewrote posted refund'; EXCEPTION WHEN check_violation THEN NULL; END;
		BEGIN UPDATE commerce.orders SET exchange_rate='3' WHERE id=1;
			RAISE EXCEPTION 'changed frozen rate'; EXCEPTION WHEN check_violation THEN NULL; END;
	END $$`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	up(t)
	holds(t, db, "round trip retains the final component balance", `
		SELECT sum(shop_net_minor)=201 AND sum(net)=4.01 FROM commerce.order_refund_allocations WHERE line_id=8`)
}
