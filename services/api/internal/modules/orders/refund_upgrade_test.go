package orders

import (
	"os"
	"testing"

	"github.com/google/uuid"
)

func TestManualRefundAfterTaxRateUpgrade(t *testing.T) {
	s := newShop(t)
	id, line := s.shippedOrder()
	s.paid(id)
	// The old manual posting retained line tax but no per-rate breakdown.
	s.exec(`UPDATE commerce.order_shipping_lines SET taxes_by_rate='{"9":"0.95"}' WHERE order_id=$1`, id)
	s.exec(`WITH r AS (INSERT INTO commerce.order_refunds(order_id,kind,amount,tax_amount,refund_shipping)
		VALUES($1,'manual',26.77,4.28,true) RETURNING id)
		INSERT INTO commerce.order_refund_allocations(order_id,refund_id,line_id,shipping_id,quantity,net,tax)
		SELECT $1,r.id,$2::bigint,NULL::bigint,1,20,3.80 FROM r UNION ALL
		SELECT $1,r.id,NULL,s.id,0,2.49,0.48 FROM r, commerce.order_shipping_lines s WHERE s.order_id=$1`, id, line)
	s.exec(`UPDATE commerce.orders SET refunded_total=26.77,funds_state='partially_refunded' WHERE id=$1`, id)

	migration, err := os.ReadFile("../../../../../db/migrations/000084_refund_tax_rates.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	s.exec(string(migration))
	for _, in := range []RefundInput{
		{Amount: "23.80", Items: []RefundLine{{ID: line, Quantity: 1}}},
		{Amount: "2.97", RefundShipping: true},
	} {
		in.IdempotencyKey = uuid.NewString()
		if _, err := s.svc.Refund(t.Context(), s.actor, id, in); err != nil {
			t.Fatalf("remaining refund %s: %v", in.Amount, err)
		}
	}
	if o := s.order(id); o.TotalRefunded != "53.54" || o.LineItems[0].RefundedQuantity != 2 || o.ShippingLines[0].RefundedTax != "0.95" {
		t.Fatalf("expected exact item and shipping balances, got total refund %s", o.TotalRefunded)
	}
}
