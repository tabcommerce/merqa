package postgres_test

import (
	"testing"

	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

// Execute the writes under their deployed grants. EXPLAIN alone cannot check
// the order lock and prior posting reads inside the trigger.
func TestComponentMoneyRoles(t *testing.T) {
	for _, role := range []string{"storefront", "api", "jobs"} {
		t.Run(role, func(t *testing.T) {
			p := roletest.Begin(t, pgtest.Pool(t), "../../../../../db/roles/"+role+".sql", "money_"+role+"_")
			p.Owner(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition)
				VALUES(4,'Offer','automatic','active',now(),'{"version":1}')`)
			const sale = `INSERT INTO commerce.orders(id,currency,price_decimals,shop_currency,shop_price_decimals,exchange_rate,total_amount)
				VALUES(1,'CAD',2,'USD',2,'2',4);
				INSERT INTO commerce.order_lines(order_id,id,total_net,quantity) VALUES(1,1,4,1);
				INSERT INTO commerce.order_shipping_lines(order_id,amount) VALUES(1,0);
				INSERT INTO commerce.order_discounts(order_id,discount_amount) VALUES(1,0.05);
				INSERT INTO commerce.order_discount_allocations(order_line_id,discount_id,amount_minor,occupied_quantity,is_gift)
				VALUES(1,4,5,1,false)`
			if role == "storefront" {
				if err := p.Keep(sale); err != nil {
					t.Fatal(err)
				}
				p.Refuses(`UPDATE commerce.orders SET shop_total_minor=0`,
					`UPDATE commerce.order_lines SET shop_total_net_minor=0`,
					`UPDATE commerce.order_discount_allocations SET shop_amount_minor=0`,
					`INSERT INTO commerce.order_refunds(order_id,amount) VALUES(1,1)`)
				return
			}
			p.Owner(sale)
			if err := p.Keep(`WITH posted AS (
				INSERT INTO commerce.order_refunds(order_id,amount) VALUES(1,0.01) RETURNING id,order_id)
				INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax)
				SELECT order_id,id,1,1,0.01,0 FROM posted`); err != nil {
				t.Fatal(err)
			}
			if err := p.Keep(`UPDATE commerce.order_discount_allocations SET refunded_minor=1 WHERE order_line_id=1`); err != nil {
				t.Fatal(err)
			}
			var matched bool
			if err := p.QueryRow(`SELECT r.shop_amount_minor=1 AND a.shop_net_minor=1 AND a.cancelled_qty=1 AND a.matched_return_qty=0 AND d.shop_amount_minor=3 AND d.shop_refunded_minor=1
				FROM commerce.order_refunds r JOIN commerce.order_refund_allocations a ON a.refund_id=r.id
				JOIN commerce.order_discount_allocations d ON d.order_line_id=a.line_id WHERE r.order_id=1`).Scan(&matched); err != nil || !matched {
				t.Fatalf("posted component amounts under %s: %v", role, err)
			}
			p.Refuses(`UPDATE commerce.order_discount_allocations SET shop_refunded_minor=0`,
				`UPDATE commerce.order_refund_allocations SET cancelled_qty=0`,
				`DELETE FROM commerce.order_refund_allocations`,
				`INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,quantity,net,tax,cancelled_qty,matched_return_qty) VALUES(1,1,1,1,0,0,0,1)`)
		})
	}
}
