package bootstrap

import "testing"

func TestUpgradeLegacyShopMoney(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 75))
	up(t)
	run(t, db, `
INSERT INTO public.store_markets(markets,updated_at) VALUES
 ('[{"id":"home","primary":true,"currency":"USD","currency_decimals":2},{"id":"away","primary":false}]','2026-01-02');
INSERT INTO commerce.orders(id,source,market_id,order_state,currency,price_decimals,exchange_rate,total_amount,refunded_total,created_at)
VALUES (1,'storefront','home','processing','USD',2,'1.00',30,10,'2026-01-03'),
       (2,'admin','','completed','JPY',0,'1',500,0,'2026-01-01'),
       (3,'storefront','','completed','CAD',2,'1',14,0,'2026-01-01'),
       (4,'storefront','away','processing','USD',2,'1',30,0,'2026-01-03'),
       (5,'storefront','home','processing','USD',2,'1',30,0,'2026-01-01'),
       (6,'import','','completed','USD',2,'1',30,0,'2026-01-03'),
       (7,'storefront','home','completed','USD',2,'1.2',30,0,'2026-01-03'),
       (8,'admin','','processing','USD',2,'bad',30,0,'2026-01-03'),
       (10,'storefront','away','completed','USD',2,'1',30,0,'2026-01-05'),
       (11,'storefront','away','completed','USD',3,'1',30,0,'2026-01-05'),
       (12,'storefront','away','completed','EUR',2,'1',30,0,'2026-01-05');
UPDATE commerce.orders SET checkout_id=gen_random_uuid() WHERE source='storefront';
INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,refunded_qty,refunded_net,refunded_tax)
 VALUES(11,1,3,30,0,1,10,0);
INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind,lines,shipping_lines)
 VALUES(21,1,10,0,'manual','[{"line_id":11,"quantity":1,"net":"10","tax":"0"}]','[]');`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 88))
	up(t)
	run(t, db, `
INSERT INTO commerce.orders(id,source,market_id,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount)
VALUES(9,'admin','','CAD',2,'USD',2,'2',10);
INSERT INTO commerce.store_settings(currency,price_decimals,created_at,updated_at) VALUES ('USD',2,'2026-01-04','2026-01-04');`)
	t.Setenv("MIGRATIONS_DIR", dir)
	up(t)
	holds(t, db, "order, sale and posted refund retain their identities and use one basis", `
SELECT o.shop_currency='USD' AND o.shop_price_decimals=2 AND o.exchange_rate='1.00'
 AND o.shop_total_minor=3000 AND o.shop_refunded_minor=1000 AND l.shop_total_net_minor=3000
 AND r.amount=10 AND r.shop_amount_minor=1000 AND a.shop_net_minor=1000 AND a.shop_tax_minor=0
FROM commerce.orders o JOIN commerce.order_lines l ON l.order_id=o.id
 JOIN commerce.order_refunds r ON r.order_id=o.id JOIN commerce.order_refund_allocations a ON a.refund_id=r.id
WHERE o.id=1 AND l.id=11 AND r.id=21 AND a.line_id=l.id`)
	holds(t, db, "native shop units survive changes, ambiguous units remain unknown and existing FX is preserved", `
SELECT array_agg(shop_currency ORDER BY id) = ARRAY['USD','JPY','CAD',NULL,NULL,NULL,NULL,NULL,'USD']
 AND array_agg(shop_total_minor ORDER BY id) = ARRAY[3000,500,1400,NULL,NULL,NULL,NULL,NULL,500]::bigint[]
FROM commerce.orders WHERE id<=9`)
	holds(t, db, "only the matching currency and precision from a contemporaneous settings revision qualify", `
SELECT array_agg(shop_total_minor ORDER BY id) = ARRAY[3000,NULL,NULL]::bigint[]
FROM commerce.orders WHERE id>=10`)
	run(t, db, `
INSERT INTO commerce.order_refunds(id,order_id,amount,tax_amount,kind) VALUES(22,1,5,0,'manual');
UPDATE commerce.orders SET refunded_total=15 WHERE id=1;
DO $$ BEGIN
 BEGIN UPDATE commerce.orders SET shop_currency='EUR' WHERE id=1;
  RAISE EXCEPTION 'order became mutable'; EXCEPTION WHEN check_violation THEN NULL; END;
 BEGIN UPDATE commerce.order_refunds SET amount=9 WHERE id=21;
  RAISE EXCEPTION 'refund became mutable'; EXCEPTION WHEN check_violation THEN NULL; END;
END $$`)
	holds(t, db, "later postings use the recovered basis", `
SELECT shop_refunded_minor=1500 AND (SELECT sum(shop_amount_minor)=1500 FROM commerce.order_refunds WHERE order_id=1)
FROM commerce.orders WHERE id=1`)
	commerceAudit(t, db, true)
}

func TestLegacyMoneyWithUnsetStoreCurrency(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 75))
	up(t)
	run(t, db, `
INSERT INTO public.store_markets(markets,updated_at) VALUES
 ('[{"id":"home","primary":true,"currency":"USD","currency_decimals":2},{"id":"away","primary":false}]','2026-01-01');
INSERT INTO commerce.store_settings(currency,price_decimals,created_at,updated_at)
 VALUES (NULL,NULL,'2026-01-02','2026-01-02');
INSERT INTO commerce.orders(id,source,market_id,checkout_id,order_state,currency,price_decimals,exchange_rate,total_amount,created_at)
VALUES (1,'storefront','home',gen_random_uuid(),'processing','USD',2,'1',19,'2026-01-03'),
       (2,'storefront','away',gen_random_uuid(),'processing','USD',2,'1',19,'2026-01-03');`)
	t.Setenv("MIGRATIONS_DIR", dir)
	up(t)
	holds(t, db, "unset currency settings leave primary market evidence usable", `
SELECT array_agg(shop_total_minor ORDER BY id) = ARRAY[1900,NULL]::bigint[] FROM commerce.orders`)
}
