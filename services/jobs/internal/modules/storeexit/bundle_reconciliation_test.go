package storeexit

import (
	"bytes"
	"tabcommerce.io/jobs/internal/persistence/postgres/exitrestore"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
	"testing"
	"time"
)

func TestReconciliationFindingsRoundTrip(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO commerce.payment_reconciliation_findings(provider,mode,merchant,provider_txn_id,kind,status,occurred_at,actual) SELECT 'stripe','test','a',i::text,'amount','acknowledged',now(),'{"Amount":11}' FROM generate_series(1,257) i`); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	n, err := writeReconciliation(ctx, sqlc.New(db), store, time.Time{}, &archive)
	if err != nil || n != 257 {
		t.Fatal(n, err)
	}
	if _, err = db.Exec(ctx, "TRUNCATE commerce.payment_reconciliation_findings RESTART IDENTITY"); err != nil {
		t.Fatal(err)
	}
	if err = restoreReconciliation(ctx, exitrestore.New(db), store, time.Time{}, &archive, n); err != nil {
		t.Fatal(err)
	}
	var restored int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_reconciliation_findings WHERE id::text=provider_txn_id AND NOT mail_pending AND status='acknowledged' AND actual='{"Amount":11}'`).Scan(&restored); err != nil || restored != 257 {
		t.Fatal(restored, err)
	}

	var next int64
	if err = db.QueryRow(ctx, `INSERT INTO commerce.payment_reconciliation_findings(provider,mode,merchant,provider_txn_id,kind,occurred_at) VALUES ('stripe','test','a','next','amount',now()) RETURNING id`).Scan(&next); err != nil || next <= 257 {
		t.Fatal(next, err)
	}
}
