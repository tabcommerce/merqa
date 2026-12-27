package bootstrap

import "testing"

func TestDiscountHistoryConservation(t *testing.T) {
	db, dir, _ := upgradeDB(t)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 76))
	up(t)
	run(t, db, `
		INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition,per_customer_limit)
		VALUES(9,'Trial','automatic','active',now(),'{"version":1}',1);
		INSERT INTO commerce.customers(id,email) VALUES(42,'one@example.test'), (43,'renamed@example.test');
		INSERT INTO commerce.orders(id,customer_id,order_state,billing_address,guest_checkout) VALUES
		 (1,42,'processing','{}',false),
		 (2,42,'processing','{"email":" One@example.test "}',true),
		 (3,43,'processing','{"email":"prior@example.test"}',true),
		 (4,43,'processing','{}',false);
		INSERT INTO commerce.discount_usage VALUES(9,4);
		INSERT INTO commerce.discount_redemptions(discount_id,order_id,customer_key) VALUES
		 (9,1,'customer:42'), (9,2,'email:one@example.test'), (9,3,'email:prior@example.test'), (9,4,'customer:42')`)
	t.Setenv("MIGRATIONS_DIR", through(t, dir, 77))
	up(t)
	holds(t, db, "retain all four uses, join only attested owners", `
		SELECT count(*)=4 AND (SELECT used=4 FROM commerce.discount_usage WHERE discount_id=9)
		 AND count(*) FILTER(WHERE order_id IN (1,2) AND subject_id=(SELECT discount_subject_id FROM commerce.customers WHERE id=42))=2
		 AND count(*) FILTER(WHERE order_id IN (3,4) AND subject_id IS NULL AND identity_review)=2
		 FROM commerce.discount_redemptions`)
	if err := Run([]string{"down", "1"}); err != nil {
		t.Fatal(err)
	}
	up(t)
	holds(t, db, "no reassignment after downgrade", `SELECT count(*)=4 AND count(*) FILTER(WHERE identity_review)=2 FROM commerce.discount_redemptions`)
	if _, err := db.Exec(t.Context(), `SELECT commerce.review_discount_identity(id,42,'verified_owner') FROM commerce.discount_redemptions WHERE order_id=3`); err == nil {
		t.Fatal("review accepted a different customer")
	}
	run(t, db, `SELECT commerce.review_discount_identity(id,43,CASE WHEN order_id=3 THEN 'verified_owner' ELSE 'keep_anonymous' END)
		FROM commerce.discount_redemptions WHERE order_id IN (3,4)`)
	holds(t, db, "review is audited and never releases a historical claim", `
		SELECT (SELECT used=4 FROM commerce.discount_usage WHERE discount_id=9)
		AND (SELECT count(*)=2 FROM public.audit_events WHERE action='discount.review_identity')
		AND count(*) FILTER(WHERE identity_review)=0
		AND count(*) FILTER(WHERE order_id=3 AND subject_id=(SELECT discount_subject_id FROM commerce.customers WHERE id=43))=1
		AND count(*) FILTER(WHERE order_id=4 AND subject_id IS NULL)=1 FROM commerce.discount_redemptions`)
	if _, err := db.Exec(t.Context(), `SELECT commerce.review_discount_identity(id,43,'verified_owner') FROM commerce.discount_redemptions WHERE order_id=4`); err == nil {
		t.Fatal("review resurrected an anonymous claim")
	}
}
