package dataretention

import (
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/customdata"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

func TestErasureDetachesDiscountClaims(t *testing.T) {
	ctx := t.Context()
	db := pgtest.FreshDB(t)
	store := pgtest.Store(t, db)
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO commerce.customers(id,email) VALUES(42,'one@example.test'),(43,'other@example.test');
		INSERT INTO commerce.orders(id,customer_id,billing_address) VALUES
		    (1,NULL,'{"email":" One@example.test "}'), (2,42,'{"email":"one@example.test"}'), (3,43,'{}');
		INSERT INTO commerce.discounts(id,title,method,status,starts_at,definition)
		    VALUES(1,'Offer','automatic','active',now(),'{"version":1}'),(2,'Review','automatic','active',now(),'{"version":1}');
		INSERT INTO commerce.discount_usage VALUES(1,3),(2,1);
		INSERT INTO commerce.discount_redemptions(discount_id,order_id,identity_review) VALUES(2,1,true);
		INSERT INTO commerce.discount_redemptions(discount_id,order_id,subject_id)
		    SELECT 1,o.id,c.discount_subject_id FROM commerce.orders o JOIN commerce.customers c ON c.id=o.customer_id`); err != nil {
		t.Fatal(err)
	}
	jobs := roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "privacy_quota_")
	worker := Erasures{DB: jobs, CustomDataUsage: customdata.ApplyUsage, Logger: logger}
	for _, tc := range []struct {
		email         string
		source, buyer any
		linked        int
	}{
		{"", uuid.New(), 42, 3},
		{"one@example.test", nil, nil, 2},
		{"", store, 42, 1},
	} {
		if _, err := db.Exec(ctx, `INSERT INTO commerce.privacy_erasures(requested_by,email,customer_source_id,customer_id,state)
		 VALUES(gen_random_uuid(),$1,$2,$3,'accounts')`, tc.email, tc.source, tc.buyer); err != nil {
			t.Fatal(err)
		}
		if claimed, err := worker.RunOne(ctx); !claimed || err != nil {
			t.Fatal(claimed, err)
		}
		var ok bool
		if err := db.QueryRow(ctx, `SELECT count(*)=3 AND count(subject_id)=$1 AND
			bool_and((subject_id IS NOT NULL)=(order_id>3-$1::bigint))
			AND (SELECT used=3 FROM commerce.discount_usage WHERE discount_id=1)
			AND (SELECT identity_review=($1::bigint=3) AND subject_id IS NULL FROM commerce.discount_redemptions WHERE discount_id=2)
			FROM commerce.discount_redemptions WHERE discount_id=1`, tc.linked).Scan(&ok); err != nil || !ok {
			t.Fatalf("expected %d remaining links with unchanged global count: %v", tc.linked, err)
		}
	}
}
