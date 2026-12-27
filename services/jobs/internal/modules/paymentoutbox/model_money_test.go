package paymentoutbox

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/pgtest"
)

// A failed local commit can only reapply the same leased confirmation. Losing
// the next acknowledgement must return its witness without reallocating.
func TestOneConfirmedRefund(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	store := pgtest.Store(t, db)
	f := fixture{db}
	cmd, receipt, checkout := uuid.New(), uuid.New(), uuid.New()
	f.exec(t, `INSERT INTO commerce.orders(id,checkout_id,provider_reference,version,currency,price_decimals,total_amount,tax_total,refunded_total)
 VALUES(51,$1,'payment',7,'USD',2,31,1,0)`, checkout)
	f.exec(t, `INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax) VALUES(83,51,1,10,1),(84,51,1,20,0)`)
	f.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale)
 VALUES($1,'native',$2,2,1,'test','test','account',1,'payment','USD',3100,51,7,2)`, receipt, checkout.String())
	f.exec(t, `INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version)
 VALUES($1,$2,gen_random_uuid(),sha256('intent'),1100,0,'{"83":{"quantity":1,"net":1000,"taxes":{"9":100}}}','online','confirmed','refund',7)`, receipt, cmd)
	arg := sqlc.ApplyNativeRefundParams{EventID: uuid.New()}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.payment_outbox(event_id,business_key,topic,body,state,due_at,job_id,wake_hash)
 VALUES($1,$2,'payment.recheck','fact','working',now()+interval '60 seconds',4,sha256('wake')) RETURNING digest,wake_hash`, arg.EventID, "refund:"+cmd.String()).Scan(&arg.Digest, &arg.WakeHash); err != nil {
		t.Fatal(err)
	}
	// Even if the expected order version still matches, a confirmed refund
	// cannot post against units already reserved by an outstanding return.
	t.Run("outstanding return without a version change", func(t *testing.T) {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, `WITH h AS (INSERT INTO commerce.order_fulfillments(order_id,location_id) VALUES(51,1) RETURNING id),
 items AS (INSERT INTO commerce.order_fulfillment_lines(order_id,fulfillment_id,line_id,position,quantity)
 SELECT 51,id,83,1,1 FROM h RETURNING fulfillment_id),
 r AS (INSERT INTO commerce.order_returns(order_id,status) VALUES(51,'authorized') RETURNING id)
 INSERT INTO commerce.order_return_lines(order_id,return_id,fulfillment_id,line_id,authorized_qty,received_qty)
 SELECT 51,r.id,items.fulfillment_id,83,1,0 FROM r CROSS JOIN items`); err != nil {
			t.Fatal(err)
		}
		if _, err = sqlc.New(tx).ApplyNativeRefund(ctx, arg); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("overlapping refund was not withheld: %v", err)
		}
		var unchanged bool
		if err = tx.QueryRow(ctx, "SELECT version=7 AND refunded_total=0 AND NOT EXISTS(SELECT FROM commerce.order_refunds) FROM commerce.orders WHERE id=51").Scan(&unchanged); err != nil || !unchanged {
			t.Fatalf("conflict changed order: %v", err)
		}
	})
	// No posting witness exists, so a changed version requires a review.
	f.exec(t, `UPDATE commerce.orders SET version=8 WHERE id=51`)
	q := sqlc.New(db)
	finish := sqlc.FinishPaymentFactParams{EventID: arg.EventID, Digest: arg.Digest, Job: 4, State: "ready"}
	if state, err := q.FinishPaymentFact(ctx, finish); err != nil || state != "quarantined" {
		t.Fatalf("version conflict: %s %v", state, err)
	}
	f.count(t, 1, `SELECT count(*) FROM commerce.refund_review WHERE review_state='confirmed_review'`)
	f.count(t, 1, `SELECT count(*) FROM commerce.payment_refunds WHERE command_id=$1 AND state='confirmed'`, cmd)
	f.exec(t, `UPDATE commerce.orders SET version=7 WHERE id=51`)
	if n, err := q.RedrivePaymentFact(ctx, sqlc.RedrivePaymentFactParams{ExpectedIdentity: store, EventID: arg.EventID, Digest: arg.Digest}); err != nil || n != 1 {
		t.Fatalf("redrive: %d %v", n, err)
	}
	f.exec(t, `UPDATE commerce.payment_outbox SET state='working',due_at=now()+interval '1 minute',wake_hash=sha256('wake') WHERE event_id=$1`, arg.EventID)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = sqlc.New(tx).ApplyNativeRefund(ctx, arg); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	f.count(t, 0, `SELECT count(*) FROM commerce.order_refunds`)
	for range 2 {
		if _, err = sqlc.New(db).ApplyNativeRefund(ctx, arg); err != nil {
			t.Fatal(err)
		}
	}
	if state, err := q.FinishPaymentFact(ctx, finish); err != nil || state != "ready" {
		t.Fatalf("lost acknowledgement triggered a second review: %s %v", state, err)
	}
	f.count(t, 1, `SELECT count(*) FROM commerce.order_refunds WHERE amount=11 AND tax_amount=1 AND ledger_refund_id=$1`, cmd)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_refund_allocations WHERE net=10 AND tax=1 AND line_id=83 AND quantity=1 AND cancelled_qty=1 AND matched_return_qty=0 AND (taxes_by_rate->>'9')::numeric=1`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_line_sales WHERE id=84 AND refunded_qty=0 AND refunded_net=0`)
	f.count(t, 1, `SELECT count(*) FROM commerce.orders WHERE refunded_total=11 AND version=8`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_notes WHERE event_key=$1`, cmd.String())
}

// Both sales views expose the original six-decimal calculation, but the
// payment is captured and refunded in whole units of the order currency.
func TestConfirmedRefundUsesCapturedPrecision(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	pgtest.Store(t, db)
	f := fixture{db}
	cmd, receipt, checkout := uuid.New(), uuid.New(), uuid.New()
	f.exec(t, `INSERT INTO commerce.orders(id,checkout_id,provider_reference,version,currency,price_decimals,total_amount,tax_total,refunded_total)
 VALUES(51,$1,'payment',7,'USD',2,4.40,0.40,0)`, checkout)
	f.exec(t, `INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax)
 VALUES(83,51,1,1.99,0.3781),(84,51,1,0.995,0.0049);
 INSERT INTO commerce.order_shipping_lines(id,order_id,amount,tax) VALUES(85,51,1.005,0.015)`)
	f.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale)
 VALUES($1,'native',$2,2,1,'test','test','account',1,'payment','USD',440,51,7,2)`, receipt, checkout.String())
	f.exec(t, `INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version)
 VALUES($1,$2,gen_random_uuid(),sha256('intent'),440,0,'{"83":{"quantity":1,"net":199,"taxes":{"9":38}},"84":{"quantity":1,"net":100,"taxes":{}},"shipping:85":{"quantity":0,"net":101,"taxes":{"9":2}}}','online','confirmed','refund',7)`, receipt, cmd)
	arg := sqlc.ApplyNativeRefundParams{EventID: uuid.New()}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.payment_outbox(event_id,business_key,topic,body,state,due_at,job_id,wake_hash)
 VALUES($1,$2,'payment.recheck','fact','working',now()+interval '60 seconds',4,sha256('wake')) RETURNING digest,wake_hash`, arg.EventID, "refund:"+cmd.String()).Scan(&arg.Digest, &arg.WakeHash); err != nil {
		t.Fatal(err)
	}
	// Staying within the gross total cannot excuse a one-cent excess on
	// any individual component. Just below each half-cent, refuse it.
	for _, change := range []string{
		"UPDATE commerce.order_lines SET total_tax=0.374999 WHERE id=83",
		"UPDATE commerce.order_lines SET total_net=0.994999 WHERE id=84",
		"UPDATE commerce.order_shipping_lines SET amount=1.004999 WHERE id=85",
		"UPDATE commerce.order_shipping_lines SET tax=0.014999 WHERE id=85",
	} {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, change); err != nil {
			tx.Rollback(ctx)
			t.Fatal(err)
		}
		_, err = sqlc.New(tx).ApplyNativeRefund(ctx, arg)
		if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
			t.Fatal(rollbackErr)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("excess accepted after %s: %v", change, err)
		}
	}
	for range 2 {
		if _, err := sqlc.New(db).ApplyNativeRefund(ctx, arg); err != nil {
			t.Fatal(err)
		}
	}
	f.count(t, 1, `SELECT count(*) FROM commerce.order_line_sales WHERE id=83 AND refunded_net=1.99 AND refunded_tax=0.38 AND total_tax=0.3781`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_line_sales WHERE id=84 AND refunded_net=1 AND refunded_tax=0`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_shipping_sales WHERE id=85 AND refunded_total=1.01 AND refunded_tax=0.02`)
	f.count(t, 1, `SELECT count(*) FROM commerce.orders WHERE refunded_total=4.40 AND funds_state='refunded' AND version=8`)
	f.count(t, 1, `SELECT count(*) FROM commerce.order_refunds WHERE amount=4.40 AND tax_amount=0.40 AND ledger_refund_id=$1`, cmd)
}

func TestConfirmedRefundUsesCapturedTaxRates(t *testing.T) {
	db := pgtest.PristinePool(t)
	ctx := t.Context()
	pgtest.Store(t, db)
	f := fixture{db}
	cmd, receipt, checkout := uuid.New(), uuid.New(), uuid.New()
	f.exec(t, `INSERT INTO commerce.orders(id,checkout_id,provider_reference,version,currency,price_decimals,total_amount,tax_total,refunded_total)
 VALUES(51,$1,'payment',7,'USD',2,1.28,0.22,0)`, checkout)
	f.exec(t, `INSERT INTO commerce.order_lines(id,order_id,quantity,total_net,total_tax,taxes_by_rate)
 VALUES(83,51,1,1.06,0.212,'[{"rate_id":1,"total":"0.106"},{"rate_id":2,"total":"0.106"}]')`)
	const lines = `{"83":{"quantity":1,"net":106,"taxes":{"1":11,"2":11}}}`
	f.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,woo_order_id,order_version,currency_scale,original_lines)
 VALUES($1,'native',$2,2,1,'test','test','account',1,'payment','USD',128,51,7,2,$3)`, receipt, checkout.String(), lines)
	f.exec(t, `INSERT INTO commerce.payment_refunds(receipt_id,command_id,actor_id,intent_digest,amount_minor,prior_refunded,lines,kind,state,refund_reference,expected_version)
 VALUES($1,$2,gen_random_uuid(),sha256('intent'),128,0,$3,'online','confirmed','refund',7)`, receipt, cmd, lines)
	arg := sqlc.ApplyNativeRefundParams{EventID: uuid.New()}
	if err := db.QueryRow(ctx, `INSERT INTO commerce.payment_outbox(event_id,business_key,topic,body,state,due_at,job_id,wake_hash)
 VALUES($1,$2,'payment.recheck','fact','working',now()+interval '60 seconds',4,sha256('wake')) RETURNING digest,wake_hash`, arg.EventID, "refund:"+cmd.String()).Scan(&arg.Digest, &arg.WakeHash); err != nil {
		t.Fatal(err)
	}
	// A balanced command may still claim an unrelated rate or exhaust one
	// rate with another's share. Neither case may create a posting witness.
	for _, split := range []string{`{"99":22}`, `{"1":12,"2":10}`, `{"1":-1,"2":23}`} {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `UPDATE commerce.payment_refunds SET lines=jsonb_set(lines,'{83,taxes}',$1::jsonb) WHERE command_id=$2`, split, cmd); err != nil {
			tx.Rollback(ctx)
			t.Fatal(err)
		}
		_, err = sqlc.New(tx).ApplyNativeRefund(ctx, arg)
		if rollbackErr := tx.Rollback(ctx); rollbackErr != nil {
			t.Fatal(rollbackErr)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("invalid distribution %s was not rejected: %v", split, err)
		}
	}
	for range 2 {
		if _, err := sqlc.New(db).ApplyNativeRefund(ctx, arg); err != nil {
			t.Fatal(err)
		}
	}
	f.count(t, 1, `SELECT count(*) FROM commerce.order_refund_allocations WHERE line_id=83 AND net=1.06 AND tax=.22 AND taxes_by_rate='{"1":0.11,"2":0.11}'`)
}
