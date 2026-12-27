package orders

import (
	"testing"

	"github.com/google/uuid"
)

func TestShipmentCorrectionAndReversal(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	order := s.place(ManualLine{ProductID: s.shirt, Quantity: 3})
	s.paid(order)
	line := s.order(order).LineItems[0].ID
	in := ShipmentInput{Items: []ShipmentItem{{LineItemID: line, Quantity: 1}}}
	o, err := s.svc.CreateShipment(ctx, s.actor, order, in)
	if err != nil {
		t.Fatal(err)
	}
	first := o.Shipments[0].ID
	in.TrackingNumber = "TRACK-1"
	o, err = s.svc.UpdateShipment(ctx, s.actor, order, first, in)
	if err != nil || len(o.Shipments) != 1 || o.Shipments[0].ID != first {
		t.Fatal("tracking changed shipment", o.Shipments, err)
	}
	s.exec(`INSERT INTO commerce.shipping_labels(order_id,fulfillment_id,provider,idempotency_key,attempt,status,carrier,service,receipt)
	 SELECT order_id,id,'shippo','test-label',1,'purchased','DHL','parcel','{}' FROM commerce.order_fulfillments WHERE order_id=$1`, order)
	in.Items[0].Quantity = 2
	in.IdempotencyKey = uuid.NewString()
	_, err = s.svc.UpdateShipment(ctx, s.actor, order, first, in)
	refused(t, err, 409, "shipment_linked")
	_, err = s.svc.DeleteShipment(ctx, s.actor, order, first)
	refused(t, err, 409, "shipment_linked")
	s.exec(`UPDATE commerce.shipping_labels SET status='voided' WHERE order_id=$1`, order)

	var replacement int64
	for range 2 {
		o, err = s.svc.UpdateShipment(ctx, s.actor, order, first, in)
		if err != nil || len(o.Shipments) != 1 || o.Shipments[0].ID == first || o.LineItems[0].PendingQuantity != 1 {
			t.Fatal("corrected shipment", o.Shipments, err)
		}
		if replacement != 0 && o.Shipments[0].ID != replacement {
			t.Fatal("duplicate correction")
		}
		replacement = o.Shipments[0].ID
	}
	o, err = s.svc.DeleteShipment(ctx, s.actor, order, replacement)
	if err != nil || len(o.Shipments) != 0 || o.LineItems[0].PendingQuantity != 3 {
		t.Fatal("pending after reversal", o.Shipments, err)
	}
	if s.count(`SELECT count(*) FROM commerce.order_fulfillments f
	  JOIN commerce.order_fulfillment_lines l ON f.id=l.fulfillment_id
	  JOIN commerce.order_operation_receipts r ON r.order_id=f.order_id AND r.action='order.shipment_reverse' AND r.response->>'fulfillment_id'=f.id::text
	  JOIN commerce.order_notes n ON n.order_id=r.order_id AND n.kind='shipment_reversed' AND n.params=r.response AND NOT n.customer_visible
	  WHERE f.order_id=$1 AND f.status='reversed' AND f.tracking_number='TRACK-1' AND r.response->>'user_id'=$2 AND r.response ? 'reversed_at'
	  AND ((l.quantity=1 AND r.response ? 'replacement_id' AND r.response->>'reason'='items_corrected') OR
	       (l.quantity=2 AND r.response->>'reason'='admin_reversal'))`, order, s.actor.UserID.String()) != 2 {
		t.Fatal("lost original facts, actor or reversal evidence")
	}
}
