package notifications

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// N-3: an order's mail lists its lines, subtotal, discount and delivery on the basis the checkout
// showed (orders.prices_include_tax), so the rows of the mail add up like the rows of the checkout did.
// The order is the German one of the regression: 59.00 + a free 19.00 tote, 10% off, 4.90 delivery, 19% tax.
func TestOrderMailAmountsFollowTheOrderTaxDisplay(t *testing.T) {
	db := pgtest.Pool(t)
	pgtest.Store(t, db)
	ctx := t.Context()
	for _, c := range []struct {
		inclusive                                bool
		subtotal, discount, shipping, shirt, bag string
	}{
		{true, "92.82", "29.63", "5.83", "63.19", "0.00"},
		{false, "78.00", "24.90", "4.90", "53.10", "0.00"},
	} {
		if _, err := db.Exec(ctx, `DELETE FROM commerce.orders WHERE id=9`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO commerce.orders(id,number,currency,price_decimals,locale,billing_address,prices_include_tax,subtotal_amount,discount_total,discount_tax,shipping_total,shipping_tax,tax_total,total_amount)
			VALUES(9,'9','EUR',2,'de_DE','{"email":"buyer@example.test"}',$1,78,24.90,4.731,4.90,0.93,11.02,69.02)`, c.inclusive); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO commerce.order_lines(id,order_id,title,quantity,subtotal_net,total_net,subtotal_tax,total_tax)
			VALUES(31,9,'Linen Shirt',1,59,53.10,11.21,10.089),(32,9,'Canvas Tote',1,19,0,3.61,0)`); err != nil {
			t.Fatal(err)
		}
		row, err := sqlc.New(db).NativeNotificationOrder(ctx, 9)
		if err != nil {
			t.Fatal(err)
		}
		var vars struct {
			Order struct {
				Subtotal string `json:"subtotal_formatted"`
				Discount string `json:"discount_formatted"`
				Shipping string `json:"shipping_formatted"`
				Tax      string `json:"tax_formatted"`
				Total    string `json:"total_formatted"`
				Included bool   `json:"tax_included"`
				Items    []struct {
					Total string `json:"total_formatted"`
				} `json:"items"`
			} `json:"order"`
		}
		if err = json.Unmarshal(row.Vars, &vars); err != nil {
			t.Fatal(err)
		}
		o := vars.Order
		if o.Subtotal != c.subtotal || o.Discount != c.discount || o.Shipping != c.shipping || o.Tax != "11.02" || o.Total != "69.02" || o.Included != c.inclusive ||
			len(o.Items) != 2 || o.Items[0].Total != c.shirt || o.Items[1].Total != c.bag {
			t.Fatalf("inclusive=%t: %+v", c.inclusive, o)
		}
	}
}
