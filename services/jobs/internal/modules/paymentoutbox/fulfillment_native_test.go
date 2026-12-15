package paymentoutbox

import (
	"testing"

	"github.com/google/uuid"
	"tabcommerce.io/platform/pgtest"
)

// paid takes one native order through reserve and settlement and leaves its payment attempt as
// payments records a captured, shippable order: the state the fulfilment observer waits on.
func (n nativeCheckout) paid(quantity int) (uuid.UUID, int64) {
	n.t.Helper()
	checkout, order := n.order(quantity)
	prepare, settle := uuid.New(), uuid.New()
	n.send(n.projection(checkout, prepare, "prepare"), 200)
	paid := n.projection(checkout, settle, "settle_paid")
	n.send(paid, 200)
	n.exec(`UPDATE commerce.checkout_commands SET state='completed',lease_id=NULL,lease_until=NULL,native_permit_hash=NULL,native_claimed=false,completed_at=now() WHERE checkout_id=$1`, checkout.String())
	n.exec(`UPDATE commerce.checkout_attempts SET funds='captured',stock='deducted',projection='paid',eligibility='eligible',provider_ref=$2,order_version=3,version=5,completion_due=now()
 WHERE checkout_id=$1`, checkout.String(), paid.Reference)
	n.exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale,woo_hold_reasons)
 VALUES(gen_random_uuid(),'native',$1,1,1,'stripe','test','account',1,$2,'EUR',1250,$3,3,2,'{}')`, checkout.String(), paid.Reference, order)
	return checkout, order
}

func (n nativeCheckout) fulfilled(order int64) (facts int64, completed bool, claimed bool) {
	n.t.Helper()
	n.scan(`SELECT (SELECT count(*) FROM commerce.payment_outbox WHERE topic='order.fulfilled' AND convert_from(body,'UTF8')::jsonb#>>'{resource,id}'=$1::bigint::text),
 a.native_completed_at IS NOT NULL, a.completion_claim IS NOT NULL FROM commerce.checkout_attempts a WHERE a.woo_order_id=$1`, []any{order}, &facts, &completed, &claimed)
	return
}

// CASE-LEDGER-FULFILLMENT-NATIVE: the store has no Woo connection. Its paid order's completion is read
// from the store's own order and enqueued once for Jobs, however often the completion is delivered.
func TestFulfillmentRunsWithoutWooConnection(t *testing.T) {
	db := pgtest.Pool(t)
	n := nativeCheckoutOn(t, db, 5)
	_, order := n.paid(2)
	var connections int64
	n.scan(`SELECT (to_regclass('woo_connections') IS NOT NULL)::int`, nil, &connections)
	if connections != 0 {
		t.Fatal("the fixture store has a Woo connection")
	}
	if facts, completed, claimed := n.fulfilled(order); facts != 0 || completed || claimed {
		t.Fatalf("before completion: %d facts, completed %v, claimed %v", facts, completed, claimed)
	}
	stale := uuid.New()
	n.exec(`UPDATE commerce.checkout_attempts SET completion_claim=$1,completion_due=now()+interval '1 minute'`, stale)
	var proof []byte
	n.scan(`SELECT a.completion_claim, commerce.checkout_fulfillment_source(a.completion_claim) FROM commerce.checkout_attempts a`, []any{}, &stale, &proof)
	if len(proof) == 0 {
		t.Fatal("a paid native order has no fulfilment proof")
	}

	// The merchant completes the order; the same transaction announces it.
	n.exec(`UPDATE commerce.orders SET order_state='completed',completed_at=now() WHERE id=$1`, order)

	if facts, completed, claimed := n.fulfilled(order); facts != 1 || !completed || claimed {
		t.Fatalf("after completion: %d facts, completed %v, claimed %v", facts, completed, claimed)
	}

	// Replays change nothing: another completion, and the earlier claim with its proof.
	n.exec(`UPDATE commerce.orders SET order_state=order_state WHERE id=$1`, order)
	var wrote bool
	n.scan(`SELECT commerce.record_checkout_fulfillment($1,$2,now())`, []any{stale, proof}, &wrote)
	if facts, _, _ := n.fulfilled(order); facts != 1 || wrote {
		t.Fatalf("after replay: %d facts, stale claim wrote %v", facts, wrote)
	}
}
