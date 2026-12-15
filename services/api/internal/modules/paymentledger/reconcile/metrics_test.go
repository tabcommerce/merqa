package reconcile

import (
	"testing"
	"time"

	"tabcommerce.io/platform/enginemetrics"
)

func TestPaymentSnapshot(t *testing.T) {
	r, _, db := fixture(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked';
 INSERT INTO commerce.orders(id,checkout_id,order_state,funds_state)
 SELECT i,gen_random_uuid(),'pending','unpaid' FROM generate_series(1,5) i;
 INSERT INTO commerce.checkout_attempts(checkout_id,quote_revision,attempt_id,source,generation,frozen_quote,inventory_identity,cart_change_id,abandon_at,provider,mode,merchant,connection_generation,funds,created_at)
 SELECT checkout_id::text,1,1,'native',1,'{}','{}',gen_random_uuid(),now(),'stripe','test','acct_fixture',1,f,now()-age
 FROM commerce.orders JOIN (VALUES
 (1,'unpaid',interval '1 minute'),
 (2,'requires_action',interval '2 minutes'),
 (3,'processing',interval '3 minutes'),
 (4,'failed',interval '1 hour'),
 (5,'captured',interval '2 hours')) x(id,f,age) USING(id)`)
	if err != nil {
		t.Fatal(err)
	}
	var got enginemetrics.Payment
	r.Observe = func(p enginemetrics.Payment) { got = p }
	if _, err = r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	if got.Pending != 3 || got.Findings != 0 || got.Updated == 0 || time.Since(time.Unix(got.Oldest, 0)) < 3*time.Minute || got.Updated-got.Oldest > 185 {
		t.Fatal(got)
	}
}

// The inspection at the beginning of the next turn sees committed findings.
func checkFindingSnapshot(t *testing.T, r Runner, want int64) {
	t.Helper()
	var got enginemetrics.Payment
	r.Observe = func(p enginemetrics.Payment) { got = p }
	if _, err := r.Turn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got.Findings != want {
		t.Fatalf("findings %d, want %d", got.Findings, want)
	}
}
