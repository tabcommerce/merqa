package paymentoutbox

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestReclaimAfterLatePayment(t *testing.T) {
	n := newNativeCheckout(t, 3)
	checkout, order := n.order(1)
	_, other := n.order(1)
	n.exec(`INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,usage_limit)
	    VALUES (1,'First','automatic','active',now(),'{"version":1}',1),
	           (2,'Second','automatic','active',now(),'{"version":1}',1);
	    INSERT INTO commerce.discount_usage VALUES (1,1),(2,1)`)
	n.exec(`INSERT INTO commerce.discount_redemptions(discount_id,order_id) VALUES(1,$1),(2,$1)`, order)
	n.send(n.projection(checkout, uuid.New(), "prepare"), 200)
	n.send(n.projection(checkout, uuid.New(), "settle_failed"), 200)
	n.exec(`INSERT INTO commerce.discount_redemptions(discount_id,order_id) VALUES(2,$1)`, other)
	n.exec(`UPDATE commerce.discount_usage SET used=1 WHERE discount_id=2`)
	paid := n.projection(checkout, uuid.New(), "settle_paid")
	for range 2 {
		w := n.send(paid, 200)
		if !w.Paid || !slices.Contains(w.Holds, "manual_review") {
			t.Fatalf("late payment witness: %+v", w)
		}
	}
	var ok bool
	n.scan(`SELECT funds_state='paid' AND provider_reference=$2
		AND (SELECT count(*)=2 FROM commerce.discount_redemptions WHERE order_id=$1 AND quota_review AND status='released')
		AND (SELECT sum(used)=1 FROM commerce.discount_usage)
		FROM commerce.orders WHERE id=$1`, []any{order, paid.Reference}, &ok)
	if !ok {
		t.Fatal("partial reclaim or missing funds")
	}
	if _, err := n.db.Exec(t.Context(), `UPDATE commerce.orders SET fulfillment_holds='{}' WHERE id=$1`, order); err == nil {
		t.Fatal("cleared review before reclaim")
	}
	n.exec(`UPDATE commerce.orders SET order_state='cancelled' WHERE id=$1`, other)
	n.exec(`UPDATE commerce.orders SET fulfillment_holds='{}' WHERE id=$1`, order)
	n.scan(`SELECT count(*)=2 AND bool_and(status='claimed' AND NOT quota_review)
	  AND (SELECT sum(used)=2 FROM commerce.discount_usage) FROM commerce.discount_redemptions WHERE order_id=$1`, []any{order}, &ok)
	if !ok {
		t.Fatal("manual resolution failed to reclaim both discounts")
	}
}

func releasedClaim(t *testing.T, operation string) (nativeCheckout, uuid.UUID, int64, int64) {
	n := newNativeCheckout(t, 3)
	checkout, order := n.order(1)
	_, other := n.order(1)
	n.exec(`INSERT INTO commerce.customers(id,email) VALUES(42,'buyer@example.test');
	INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,per_customer_limit)
	VALUES(1,'Trial','automatic','active',now(),'{"version":1}',1);
	INSERT INTO commerce.discount_usage VALUES(1,1)`)
	n.exec(`UPDATE commerce.orders SET customer_id=42 WHERE id=$1`, order)
	n.exec(`INSERT INTO commerce.discount_redemptions(discount_id,order_id,subject_id)
	SELECT 1,$1,discount_subject_id FROM commerce.customers WHERE id=42`, order)
	n.send(n.projection(checkout, uuid.New(), "prepare"), 200)
	n.send(n.projection(checkout, uuid.New(), operation), 200)
	n.exec(`INSERT INTO commerce.discount_redemptions(discount_id,order_id,identity_review) VALUES(1,$1,true)`, other)
	n.exec(`UPDATE commerce.discount_usage SET used=1 WHERE discount_id=1`)
	return n, checkout, order, other
}

func TestUnresolvedIdentityBlocksPaidReclaim(t *testing.T) {
	n, checkout, order, other := releasedClaim(t, "settle_failed")
	w := n.send(n.projection(checkout, uuid.New(), "settle_paid"), 200)
	if !w.Paid || !slices.Contains(w.Holds, "manual_review") {
		t.Fatalf("missing payment or review: %+v", w)
	}
	if _, err := n.db.Exec(t.Context(), `UPDATE commerce.orders SET fulfillment_holds='{}' WHERE id=$1`, order); err == nil {
		t.Fatal("cleared review with ambiguous historical quota")
	}
	n.exec(`SELECT commerce.review_discount_identity(id,NULL,'keep_anonymous') FROM commerce.discount_redemptions WHERE order_id=$1`, other)
	n.exec(`UPDATE commerce.orders SET fulfillment_holds='{}' WHERE id=$1`, order)
	var ok bool
	n.scan(`SELECT (SELECT used=2 FROM commerce.discount_usage WHERE discount_id=1)
	AND count(*)=2 AND bool_and(status='claimed' AND NOT quota_review AND NOT identity_review)
	FROM commerce.discount_redemptions`, nil, &ok)
	if !ok {
		t.Fatal("reclaim did not reconcile")
	}
}

func TestLatePaymentWithStockAndQuotaShortfalls(t *testing.T) {
	for _, operation := range []string{"settle_failed", "release"} {
		t.Run(operation, func(t *testing.T) {
			n, checkout, order, _ := releasedClaim(t, operation)
			n.exec("UPDATE commerce.stock_balances SET quantity=0")
			paid := n.projection(checkout, uuid.New(), "settle_paid")
			for range 2 {
				w := n.send(paid, 200)
				if w.Paid || w.Projection != "on-hold" || !slices.Contains(w.Holds, "stock_shortfall") || !slices.Contains(w.Holds, "manual_review") {
					t.Fatalf("missing held settlement: %+v", w)
				}
			}
			var ok bool
			n.scan(`SELECT o.provider_reference=$2 AND r.quota_review AND r.status='released'
	AND (SELECT used=1 FROM commerce.discount_usage WHERE discount_id=1)
	AND NOT EXISTS(SELECT FROM commerce.stock_movements)
	FROM commerce.orders o JOIN commerce.discount_redemptions r ON r.order_id=o.id WHERE o.id=$1`, []any{order, paid.Reference}, &ok)
			if !ok {
				t.Fatal("payment evidence, usage or stock changed")
			}

		})
	}
}
