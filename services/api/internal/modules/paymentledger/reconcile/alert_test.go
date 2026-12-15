package reconcile

import (
	"context"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest/roletest"
	"testing"
	"time"
)

func TestNewFindingAlertsOnce(t *testing.T) {
	r, admin, db := fixture(t)
	ctx := t.Context()
	var clear bool
	r.Resolve = func(context.Context, payments.Merchant) (payments.StatementReader, error) {
		return statementFunc(func(_ context.Context, s, e time.Time) ([]payments.StatementEntry, error) {
			if clear {
				return nil, nil
			}
			return []payments.StatementEntry{{ID: "pi_1", Currency: "EUR", Amount: 10, Status: "completed", At: e.Add(-time.Hour)}}, nil
		}), nil
	}
	if _, err := r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := admin.List(ctx, 0)
	if err != nil || len(list) != 1 || list[0].Kind != "missing_in_ledger" {
		t.Fatal(list, err)
	}
	jobs := roletest.Committed(t, db, "../../../../../../db/roles/jobs.sql", "recon_jobs_")
	take := func() int64 {
		tag, err := jobs.Exec(ctx, "UPDATE commerce.payment_reconciliation_findings SET mail_pending=false WHERE mail_pending")
		if err != nil {
			t.Fatal(err)
		}
		return tag.RowsAffected()
	}
	if take() != 1 {
		t.Fatal("missing email notice")
	}
	if ok, err := admin.Acknowledge(ctx, list[0].ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := admin.Request(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	list, err = admin.List(ctx, 0)
	if err != nil || len(list) != 1 || list[0].Status != "acknowledged" || take() != 0 {
		t.Fatal(list, err)
	}
	checkFindingSnapshot(t, r, 1)
	clear = true
	if err := admin.Request(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	list, err = admin.List(ctx, 0)
	if err != nil || list[0].Status != "auto_closed" {
		t.Fatal(list, err)
	}
}

func TestFailedRunsNotifyAndBackOff(t *testing.T) {
	r, admin, db := fixture(t)
	ctx := t.Context()
	r.Resolve = func(context.Context, payments.Merchant) (payments.StatementReader, error) {
		return nil, payments.ErrUnauthorized
	}
	for i, delay := range []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		if err := admin.Request(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Turn(ctx); err != nil {
			t.Fatal(err)
		}
		due, err := r.Turn(ctx)
		if err != nil || time.Until(due) > delay || time.Until(due) < delay-time.Minute {
			t.Fatal(due, err)
		}
		var pending int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.payment_reconciliation_findings WHERE kind='run_failed' AND mail_pending").Scan(&pending); err != nil || pending != i+1 {
			t.Fatal(pending, err)
		}
		checkFindingSnapshot(t, r, int64(i+1))
	}
}

func TestDuplicateAndAmountAlertTogether(t *testing.T) {
	r, admin, db := fixture(t)
	ctx := t.Context()
	at := time.Now().Add(-24 * time.Hour)
	_, err := db.Exec(ctx, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,recorded_at)
 VALUES(gen_random_uuid(),'native','other',1,1,'stripe','test','acct_fixture',1,'other','USD',100,$1)`, at)
	if err != nil {
		t.Fatal(err)
	}
	r.Resolve = func(context.Context, payments.Merchant) (payments.StatementReader, error) {
		return statementFunc(func(context.Context, time.Time, time.Time) ([]payments.StatementEntry, error) {
			dup := payments.StatementEntry{ID: "repeated", At: at}
			return []payments.StatementEntry{dup, dup, {ID: "other", Amount: 99, Currency: "USD", Status: "completed", At: at}}, nil
		}), nil
	}
	if _, err = r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := admin.List(ctx, 0)
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	var alerts int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_reconciliation_findings WHERE mail_pending AND (provider_txn_id,kind) IN (('other','amount'),('repeated','duplicate_at_provider'))`).Scan(&alerts); err != nil || alerts != 2 {
		t.Fatal(alerts, err)
	}
}

func TestOrphanRunNotifiesOwner(t *testing.T) {
	r, admin, db := fixture(t)
	ctx := t.Context()
	if err := admin.Request(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "DELETE FROM commerce.payment_grants"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Turn(ctx); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := db.QueryRow(ctx, `SELECT actual->>'reason' FROM commerce.payment_reconciliation_findings WHERE kind='run_failed' AND mail_pending`).Scan(&reason); err != nil || reason != "account_unavailable" {
		t.Fatal(reason, err)
	}
}
