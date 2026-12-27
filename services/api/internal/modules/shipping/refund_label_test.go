package shipping

import (
	"encoding/json"
	"testing"

	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
	labels "tabcommerce.io/platform/shippinglabels"
)

func TestLabelRefundWindow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		quantity int
	}{{"partial", 1}, {"full", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, f := labelHarness(t)
			h.exec(`UPDATE commerce.orders SET checkout_id=gen_random_uuid(),provider_reference='paid',currency='USD',price_decimals=2 WHERE id=10`)
			before := quoteForTest(t, s)
			h.exec(`WITH cap AS (
 INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,
 connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale)
 SELECT gen_random_uuid(),'native',checkout_id::text,1,1,'test','test','store',1,provider_reference,currency,2000,id,version,2 FROM commerce.orders WHERE id=10 RETURNING id)
 INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference)
 SELECT id,gen_random_uuid(),gen_random_uuid(),sha256('intent'),1000*$1::int,0,
 jsonb_build_object('901',jsonb_build_object('quantity',$1::int,'net',1000*$1,'taxes','{}'::jsonb)),
 'online','confirmed','refund' FROM cap`, tc.quantity)
			raw, err := s.q.LabelCustomsLines(h.ctx, sqlc.LabelCustomsLinesParams{OrderID: 10})
			var lines []labels.Line
			if err != nil || json.Unmarshal(raw, &lines) != nil || len(lines) != 2-tc.quantity || (len(lines) == 1 && (lines[0].LineItemID != 901 || lines[0].Quantity != 1)) {
				t.Errorf("customs lines after confirmation: %s %v", raw, err)
			}
			if _, err = s.Purchase(h.ctx, 10, before); err == nil || f.buys.Load() != 0 {
				t.Fatal("bought a stale quote after refund confirmation")
			}
			// A full cancellation also prevents a new domestic quote, which
			// does not require the customer to supply customs information.
			if tc.quantity == 2 {
				if _, err = s.Rates(h.ctx, 10, before.RatesInput); err == nil {
					t.Fatal("quoted a fully reserved order")
				}
				return
			}
			current := quoteForTest(t, s)
			if _, err = s.Purchase(h.ctx, 10, current); err != nil || f.buys.Load() != 1 {
				t.Fatal("fresh quote cannot ship remaining unit", err)
			}
		})
	}
}
