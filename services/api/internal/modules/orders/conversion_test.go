package orders

import (
	"testing"

	"github.com/google/uuid"
)

// The first paid transition of an order completes the conversion context checkout left pending and
// publishes order.conversion under that receipt's key, once (jobs README "Native Meta Purchase delivery").
func TestFirstPaymentPublishesThePendingConversionOnce(t *testing.T) {
	s := newShop(t)
	ctx := t.Context()
	pending := func(order int64) uuid.UUID {
		event := uuid.New()
		s.exec(`INSERT INTO commerce.order_operation_receipts(order_id,intent_key,action,status,response)
			VALUES($1,$2,'order.conversion','pending','{"marketing_consent":true}')`, order, event)
		return event
	}
	status := func(event uuid.UUID) string {
		var out string
		s.scan(`SELECT status FROM commerce.order_operation_receipts WHERE intent_key=$1`, []any{event}, &out)
		return out
	}
	published := func() int {
		return s.count(`SELECT count(*) FROM watermill_platform_events WHERE payload::jsonb->>'store_id'=$1 AND payload::jsonb->>'type'='order.conversion'`, s.actor.StoreID.String())
	}

	// Paid later: the pending context is completed and announced in the payment's transaction.
	id := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	event := pending(id)
	in := OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id)}
	if out, err := s.svc.Operate(ctx, s.actor, id, "mark-paid", "", in); err != nil || out.Status != "saved" {
		t.Fatalf("mark paid: %+v %v", out, err)
	}
	if status(event) != "completed" || published() != 1 {
		t.Fatalf("after the payment: receipt %s, %d events", status(event), published())
	}
	if n := s.count(`SELECT count(*) FROM watermill_platform_events WHERE uuid=$1 AND payload::jsonb->>'id'=$1 AND payload::jsonb->>'type'='order.conversion'
		AND payload::jsonb->>'store_id'=$2 AND payload::jsonb->>'origin'='platform' AND payload::jsonb->>'version'='1'
		AND payload::jsonb->'resource'=jsonb_build_object('kind','order','id',$3::text)`, event.String(), s.actor.StoreID.String(), ref(id)); n != 1 {
		t.Fatal("the event is not the order's conversion under the receipt's key")
	}
	// The same operation again, and a later context, announce nothing more: the order was paid once.
	if out, err := s.svc.Operate(ctx, s.actor, id, "mark-paid", "", in); err != nil || out.Status != "saved" || published() != 1 {
		t.Fatalf("repeated payment: %+v %v, %d events", out, err, published())
	}
	_, err := s.svc.Operate(ctx, s.actor, id, "mark-paid", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: s.version(id)})
	refused(t, err, 409, "not_payable")
	if published() != 1 {
		t.Fatalf("%d events after a refused payment", published())
	}

	// A test payment never tells an ad platform of a purchase: its context stays pending and nothing goes out.
	test := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	s.exec(`UPDATE commerce.orders SET payment_method='merqa_test' WHERE id=$1`, test)
	held := pending(test)
	s.paid(test)
	if status(held) != "pending" || published() != 1 {
		t.Fatalf("a test payment's conversion: receipt %s, %d events", status(held), published())
	}

	// No context (no consent at placement): nothing to announce.
	plain := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	s.paid(plain)
	if published() != 1 {
		t.Fatalf("%d events after paying an order without a conversion context", published())
	}

	// A payment that does not commit announces nothing: the receipt and the event share its transaction.
	stale := s.place(ManualLine{ProductID: s.shirt, Quantity: 1})
	kept := pending(stale)
	old := s.version(stale)
	if _, err := s.svc.SetStatus(ctx, s.actor, stale, "on-hold"); err != nil {
		t.Fatal(err)
	}
	_, err = s.svc.Operate(ctx, s.actor, stale, "mark-paid", "", OperationInput{Key: uuid.NewString(), ExpectedVersion: old})
	refused(t, err, 409, "edit_conflict")
	if status(kept) != "pending" || published() != 1 {
		t.Fatalf("a refused payment's conversion: receipt %s, %d events", status(kept), published())
	}
}
