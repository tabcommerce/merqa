package paymentoutbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"

	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/riverqueue"
)

type fixture struct{ db *pgxpool.Pool }

func setup(t *testing.T) (*fixture, *Service) {
	t.Helper()
	ctx := t.Context()
	db := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	logger := slog.New(slog.DiscardHandler)
	if err := riverqueue.Migrate(ctx, db, logger); err != nil {
		t.Fatal(err)
	}
	if err := eventbus.Initialize(ctx, db, eventbus.Topic); err != nil {
		t.Fatal(err)
	}
	jobs := roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "merqa_jobs_drain_")
	cfg := db.Config()
	cfg.ConnConfig.RuntimeParams["search_path"] += ",commerce"
	owner, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)
	f := &fixture{owner}
	f.exec(t, `CREATE TABLE test_ledger(store_id uuid, business_id text, amount int, primary key(store_id,business_id))`)
	queue, err := riverqueue.New(jobs, &river.Config{Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	return f, &Service{DB: jobs, Queue: queue, Logger: logger}
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) count(t *testing.T, want int, sql string, args ...any) {
	t.Helper()
	var n int
	if err := f.db.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil || n != want {
		t.Fatalf("%s: got %d want %d (%v)", sql, n, want, err)
	}
}

// The ledger process generates the original fact once; retries use the business key.
func (f *fixture) produce(t *testing.T, store uuid.UUID, topic, business string, commit bool) Args {
	t.Helper()
	ctx := t.Context()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	id := uuid.New()
	kind, resource := "order", "42"
	if topic == "payment.recheck" {
		kind, resource = "checkout", uuid.NewString()
	}
	body := []byte(fmt.Sprintf(`{"version":1,"store_id":%q,"id":%q,"time":"2026-12-06T01:00:00Z","type":%q,"origin":"platform","resource":{"kind":%q,"id":%q}}`, store, id, topic, kind, resource))
	if _, err = tx.Exec(ctx, `INSERT INTO store_identity(store_id) VALUES($1) ON CONFLICT DO NOTHING`, store); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO orders(id,funds_state) VALUES(42,'pending') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO test_ledger VALUES($1,$2,1088) ON CONFLICT DO NOTHING`, store, business); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO payment_outbox(event_id,topic,business_key,body) VALUES($1,$2,$3,$4) ON CONFLICT(topic,business_key) DO NOTHING`, id, topic, business, body); err != nil {
		t.Fatal(err)
	}
	var ref Args
	if err = tx.QueryRow(ctx, `SELECT (SELECT store_id FROM store_identity),event_id,digest FROM payment_outbox WHERE topic=$1 AND business_key=$2`, topic, business).Scan(&ref.StoreID, &ref.EventID, &ref.Digest); err != nil {
		t.Fatal(err)
	}
	if commit {
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return ref
}

func (f *fixture) job(t *testing.T, ref Args) *river.Job[Args] {
	t.Helper()
	var id int64
	var raw []byte
	if err := f.db.QueryRow(t.Context(), `SELECT id,args FROM river_job WHERE args->>'store_id'=$1 AND args->>'event_id'=$2 ORDER BY id DESC LIMIT 1`, ref.StoreID.String(), ref.EventID.String()).Scan(&id, &raw); err != nil {
		t.Fatal(err)
	}
	var got Args
	var keys map[string]any
	if json.Unmarshal(raw, &got) != nil || json.Unmarshal(raw, &keys) != nil || len(keys) != 3 || got != ref {
		t.Fatalf("wrong River reference: %s", raw)
	}
	return &river.Job[Args]{JobRow: &rivertype.JobRow{ID: id}, Args: got}
}

func TestTransactionalOutboxCrashWindows(t *testing.T) {
	f, s := setup(t)
	ctx := t.Context()
	store := uuid.New()
	f.produce(t, store, "order.paid", "capture-1", false)
	if ok, err := s.Dispatch(ctx); ok || err != nil {
		t.Fatalf("ghost dispatch %v %v", ok, err)
	}
	f.count(t, 0, `SELECT count(*) FROM test_ledger`)
	ref := f.produce(t, store, "order.paid", "capture-1", true)
	if again := f.produce(t, store, "order.paid", "capture-1", true); again != ref {
		t.Fatal("ledger replay changed reference")
	}
	f.count(t, 1088, `SELECT sum(amount) FROM test_ledger`)
	f.count(t, 1, `SELECT count(*) FROM payment_outbox`)
	f.count(t, 0, `SELECT count(*) FROM river_job`)
	f.exec(t, `ALTER TABLE payment_outbox ADD CONSTRAINT crash_before_enqueue_commit CHECK (job_id IS NULL)`)
	if _, err := s.Dispatch(ctx); err == nil {
		t.Fatal("expected enqueue transaction abort")
	}
	f.count(t, 0, `SELECT count(*) FROM river_job`)
	f.exec(t, `ALTER TABLE payment_outbox DROP CONSTRAINT crash_before_enqueue_commit`)
	if ok, err := s.Dispatch(ctx); !ok || err != nil {
		t.Fatalf("restart did not enqueue %v %v", ok, err)
	}
	job := f.job(t, ref)
	for _, wrong := range []Args{
		{uuid.New(), ref.EventID, ref.Digest},
		{ref.StoreID, uuid.New(), ref.Digest},
		{ref.StoreID, ref.EventID, fmt.Sprintf("%x", sha256.Sum256(nil))},
	} {
		if err := s.Work(ctx, &river.Job[Args]{JobRow: job.JobRow, Args: wrong}); err != nil {
			t.Fatal(err)
		}
	}
	f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE state='queued'`)
	f.count(t, 0, `SELECT count(*) FROM payment_outbox_receipts`)
	if err := s.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	// Lose the River completion ACK and run the same job again.
	if err := s.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, `SELECT count(*) FROM payment_outbox_receipts WHERE event_id=$1 AND digest=$2`, ref.EventID, ref.Digest)
	f.count(t, 1, `SELECT count(*) FROM watermill_platform_events WHERE uuid=$1 AND payload->>'origin'='platform' AND payload->>'store_id'=$2 AND payload->'resource'->>'id'='42'`, ref.EventID.String(), store.String())
	f.count(t, 1, `SELECT count(*) FROM orders WHERE id=42 AND funds_state='pending' AND paid_at IS NULL AND version=1`)
	f.count(t, 1, `SELECT count(*) FROM order_notes WHERE order_id=42 AND event_key=$1`, ref.EventID.String())
	f.count(t, 1088, `SELECT sum(amount) FROM test_ledger`)
}

func TestSlowRiverPickupAndExpiredWorkingLease(t *testing.T) {
	f, s := setup(t)
	ctx := t.Context()
	ref := f.produce(t, uuid.New(), "order.refunded", "refund-1", true)
	if ok, err := s.Dispatch(ctx); !ok || err != nil {
		t.Fatalf("first dispatch: %v %v", ok, err)
	}
	old := f.job(t, ref)
	f.exec(t, `UPDATE payment_outbox SET due_at=now()-interval '1 hour'`)
	if ok, err := s.Dispatch(ctx); !ok || err != nil || f.job(t, ref).ID != old.ID {
		t.Fatalf("did not extend still-runnable job in a slow queue: %v %v", ok, err)
	}
	// Worker acquired the row, then failed while publishing after writing its receipt.
	f.exec(t, `ALTER TABLE watermill_platform_events ADD CHECK(false)`)
	if err := s.Work(ctx, old); err == nil {
		t.Fatal("publication should fail")
	}
	f.count(t, 0, `SELECT count(*) FROM payment_outbox_receipts`)
	f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE state='working'`)
	f.exec(t, `ALTER TABLE watermill_platform_events DROP CONSTRAINT watermill_platform_events_check`)
	f.exec(t, `UPDATE payment_outbox SET due_at=now()-interval '1 hour'`)
	if ok, err := s.Dispatch(ctx); !ok || err != nil {
		t.Fatalf("expired working claim not rescued: %v %v", ok, err)
	}
	if err := s.Work(ctx, old); err != nil {
		t.Fatal(err)
	}
	f.count(t, 0, `SELECT count(*) FROM payment_outbox_receipts`)
	if err := s.Work(ctx, f.job(t, ref)); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, `SELECT count(*) FROM watermill_platform_events`)
}

func TestNoncanonicalEnvelopeQuarantinesWithoutBlockingStore(t *testing.T) {
	f, s := setup(t)
	ctx := t.Context()
	ref := f.produce(t, uuid.New(), "order.paid", "bad-envelope", true)
	// Go's struct decoder accepts case-insensitive field names. They are not the bus contract.
	if err := f.db.QueryRow(ctx, `UPDATE payment_outbox SET body=convert_to(replace(convert_from(body,'UTF8'),'"resource"','"Resource"'),'UTF8') WHERE event_id=$1 RETURNING digest`, ref.EventID).Scan(&ref.Digest); err != nil {
		t.Fatal(err)
	}
	next := f.produce(t, ref.StoreID, "order.paid", "other-capture", true)
	for _, r := range []Args{ref, next} {
		if ok, err := s.Dispatch(ctx); !ok || err != nil {
			t.Fatalf("dispatch: %v %v", ok, err)
		}
		if err := s.Work(ctx, f.job(t, r)); err != nil {
			t.Fatal(err)
		}
	}
	f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE event_id=$1 AND state='quarantined'`, ref.EventID)
	f.count(t, 1, `SELECT count(*) FROM watermill_platform_events WHERE uuid=$1`, next.EventID.String())
	f.count(t, 1, `SELECT count(*) FROM payment_outbox_receipts`)
}

func TestReceiptDigestControlsReplay(t *testing.T) {
	f, s := setup(t)
	ctx := t.Context()
	store := uuid.New()
	for _, conflict := range []bool{false, true} {
		ref := f.produce(t, store, "payment.recheck", fmt.Sprint(conflict), true)
		digest := ref.Digest
		state := "done"
		f.exec(t, `UPDATE payment_outbox SET state='done',recheck_resolved=true WHERE event_id=$1`, ref.EventID)
		f.exec(t, `INSERT INTO payment_outbox_receipts(event_id,consumer,digest) VALUES($1,'payment_outbox',$2)`, ref.EventID, digest)
		f.exec(t, `UPDATE payment_outbox SET state='ready' WHERE event_id=$1`, ref.EventID)
		if conflict {
			// Owner-only fault: same valid fact, different immutable bytes after its receipt.
			if err := f.db.QueryRow(ctx, `UPDATE payment_outbox SET body=body||' '::bytea WHERE event_id=$1 RETURNING digest`, ref.EventID).Scan(&ref.Digest); err != nil {
				t.Fatal(err)
			}
			state = "quarantined"
		}
		s.Recheck = func(context.Context, Args, string) error { t.Fatal("receipt must fence the external call"); return nil }
		if ok, err := s.Dispatch(ctx); !ok || err != nil {
			t.Fatalf("missing dispatch: %v %v", ok, err)
		}
		if err := s.Work(ctx, f.job(t, ref)); err != nil {
			t.Fatal(err)
		}
		f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE event_id=$1 AND state=$2`, ref.EventID, state)
		f.count(t, 1, `SELECT count(*) FROM payment_outbox_receipts WHERE event_id=$1 AND digest=$2`, ref.EventID, digest)
	}
	f.count(t, 0, `SELECT count(*) FROM watermill_platform_events`)
}

func TestFairDrainAndRecovery(t *testing.T) {
	f, s := setup(t)
	ctx := t.Context()
	a, b := uuid.New(), uuid.New()
	offline := f.produce(t, a, "payment.recheck", "attempt-1", true)

	healthy := f.produce(t, a, "order.paid", "capture-1", true)
	broken := f.produce(t, a, "order.created", "projection-2", true)
	next := func(ref Args) *river.Job[Args] {
		t.Helper()
		if ok, err := s.Dispatch(ctx); !ok || err != nil {
			t.Fatalf("expected next turn for %s: %v %v", ref.EventID, ok, err)
		}
		return f.job(t, ref)
	}
	old := next(offline)
	request, cancel := context.WithCancel(ctx)
	defer cancel()
	calls := 0
	s.Recheck = func(ioctx context.Context, ref Args, _ string) error {
		calls++
		if ref != offline {
			t.Fatal("recheck key changed")
		}
		if until, ok := ioctx.Deadline(); !ok || time.Until(until) >= leaseSeconds*time.Second {
			t.Fatal("unbounded payment process call")
		}
		// Same row is lockable and B finishes while A is still waiting outside PG.
		f.exec(t, `SELECT FROM payment_outbox WHERE event_id=$1 FOR UPDATE NOWAIT`, ref.EventID)

		cancel()
		return context.DeadlineExceeded
	}
	if err := s.Work(request, old); err != nil {
		t.Fatal(err)
	}
	if err := s.Work(ctx, next(healthy)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("no bounded recheck for offline store")
	}
	f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE event_id=$1 AND state='ready' AND due_at>now()`, offline.EventID)
	f.count(t, 1, `SELECT count(*) FROM payment_outbox_receipts WHERE event_id=$1`, healthy.EventID)
	f.count(t, 0, `SELECT count(*) FROM payment_outbox_receipts WHERE event_id=$1`, offline.EventID)
	// A slow scheduler can return after the retry has also become due. Service
	// the other fact already waiting in A; a stuck refund cannot starve its hold.
	f.exec(t, `UPDATE payment_outbox SET due_at=now() WHERE event_id=$1`, offline.EventID)
	// Owner-only fault: body does not match the stored topic. Repair the cause before redrive.
	f.exec(t, `UPDATE payment_outbox SET topic='order.paid' WHERE event_id=$1`, broken.EventID)
	if err := s.Work(ctx, next(broken)); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE event_id=$1 AND state='quarantined'`, broken.EventID)
	f.count(t, 1, `SELECT count(*) FROM watermill_platform_events`)
	f.exec(t, `UPDATE payment_outbox SET due_at=now()+interval '1 minute' WHERE event_id=$1`, offline.EventID)
	f.exec(t, `UPDATE payment_outbox SET topic='order.created' WHERE event_id=$1`, broken.EventID)
	wrong := broken
	wrong.StoreID = b
	if ok, err := s.Redrive(ctx, wrong); ok || err != nil {
		t.Fatalf("cross-store redrive: %v %v", ok, err)
	}
	if ok, err := s.Redrive(ctx, broken); !ok || err != nil {
		t.Fatalf("redrive: %v %v", ok, err)
	}
	if err := s.Work(ctx, next(broken)); err != nil {
		t.Fatal(err)
	}
	// Simulate PG time advancing to the retry deadline, even if River dropped the original job.
	f.exec(t, `UPDATE payment_outbox SET due_at=now() WHERE event_id=$1`, offline.EventID)
	again := next(offline)
	if again.ID == old.ID {
		t.Fatal("old River job reused")
	}
	s.Recheck = func(_ context.Context, ref Args, _ string) error {
		if ref != offline {
			t.Fatal("recovery minted another fact")
		}
		calls++
		if calls == 3 {
			f.exec(t, `UPDATE payment_outbox SET recheck_resolved=true WHERE event_id=$1`, ref.EventID)
		}
		return nil
	}
	if err := s.Work(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := s.Work(ctx, again); err != nil {
		t.Fatal(err)
	}
	// A successful HTTP reply without the payments role's durable result is not an ACK.
	f.count(t, 0, `SELECT count(*) FROM payment_outbox_receipts WHERE event_id=$1`, offline.EventID)
	f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE event_id=$1 AND state='ready' AND due_at>now()`, offline.EventID)
	f.exec(t, `UPDATE payment_outbox SET due_at=now() WHERE event_id=$1`, offline.EventID)
	if err := s.Work(ctx, next(offline)); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("%d rechecks; expected original + two recovery attempts", calls)
	}
	f.count(t, 3, `SELECT count(*) FROM payment_outbox_receipts`)
	f.count(t, 2, `SELECT count(*) FROM watermill_platform_events`)
}

func TestLedgerFirstCapturesMarketingOnceAndKeepsLedgerEventIdentity(t *testing.T) {
	f, s := setup(t)
	ctx := t.Context()
	ref := f.produce(t, uuid.New(), "order.paid", "captured", true)
	f.exec(t, `INSERT INTO public.klaviyo_settings(sealed_api_key,sealing_key_id,enabled,verified_at) VALUES('fixture','key',true,now());
		INSERT INTO commerce.customers(id,email,accepts_marketing) VALUES(20,'buyer@example.test',true);
		UPDATE commerce.orders SET customer_id=20,checkout_id=gen_random_uuid(),checkout_marketing_until=now()+interval '1 day' WHERE id=42`)
	if ok, err := s.Dispatch(ctx); !ok || err != nil {
		t.Fatalf("dispatch %v: %v", ok, err)
	}
	job := f.job(t, ref)
	for range 2 {
		if err := s.Work(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	f.exec(t, `UPDATE commerce.orders SET funds_state='paid',paid_at=now() WHERE id=42; SELECT commerce.publish_settled_checkout(42)`)
	f.count(t, 1, `SELECT count(*) FROM klaviyo_deliveries WHERE event_id=$1`, ref.EventID.String())
	f.count(t, 1, `SELECT count(*) FROM watermill_platform_events WHERE uuid=$1 AND payload->>'type'='order.paid'`, ref.EventID.String())
	f.count(t, 1, `SELECT count(*) FROM watermill_platform_events`)
}

func TestAbandonUnattemptedProviderOrders(t *testing.T) {
	f, s := setup(t)
	f.exec(t, `INSERT INTO commerce.orders(checkout_id,order_state,funds_state,stock_state,payment_method,created_at)
 VALUES(gen_random_uuid(),'pending','unpaid','none','merqa_stripe',now()-interval '61 minutes'),
 (gen_random_uuid(),'pending','unpaid','none','merqa_paypal',now()),
 (gen_random_uuid(),'pending','unpaid','none','cod',now()-interval '2 hours')`)
	// A stale online payment method must not allow abandonment of a held deposit.
	f.exec(t, `INSERT INTO commerce.orders(checkout_id,order_state,funds_state,stock_state,payment_method,created_at,business_purchase)
 VALUES(gen_random_uuid(),'pending','unpaid','none','merqa_stripe',now()-interval '2 hours',
 '{"location_id":"91","terms":30,"deposit_percent":20,"deposit_amount":"2.50","balance_amount":"10.00","deposit_received":true}')`)
	f.exec(t, `UPDATE commerce.orders SET source='storefront'`)
	f.exec(t, `INSERT INTO commerce.orders(source,checkout_id,order_state,funds_state,stock_state,payment_method,created_at)
 SELECT origin,gen_random_uuid(),'pending','unpaid','none',method,now()-interval '2 hours'
 FROM (VALUES('admin'),(NULL),('')) s(origin) CROSS JOIN (VALUES('merqa_paypal'),('merqa_stripe')) m(method)`)
	// A checkout with a journaled attempt belongs to the payment driver.
	n := nativeCheckoutOn(t, f.db, 5)
	f.subscribe(t)
	_, attempted := n.order(1)
	f.exec(t, `UPDATE commerce.orders SET source='storefront',payment_method='merqa_stripe',created_at=now()-interval '2 hours' WHERE id=$1`, attempted)
	s.Sweep(t.Context())
	s.Sweep(t.Context())
	f.count(t, 1, `SELECT count(*) FROM commerce.orders WHERE order_state='cancelled' AND payment_method='merqa_stripe' AND version=2`)
	f.count(t, 1, `SELECT count(*) FROM watermill_platform_events WHERE payload->>'type'='order.cancelled'`)
	f.count(t, 10, `SELECT count(*) FROM commerce.orders WHERE order_state='pending'`)
}

// Pin now() inside one transaction and deliberately supply a stale candidate
// list to the update. Discovery, locking and the fresh snapshot must agree.
func TestCheckoutExpiryBoundary(t *testing.T) {
	f, _ := setup(t)
	ctx := t.Context()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `INSERT INTO commerce.orders(source,checkout_id,order_state,funds_state,stock_state,payment_method,created_at)
 SELECT origin,gen_random_uuid(),'pending','unpaid','none',method,now()-interval '1 hour'+delta*interval '1 microsecond'
 FROM (VALUES('storefront'),('admin'),(NULL)) s(origin)
 CROSS JOIN (VALUES('merqa_stripe'),('merqa_paypal')) m(method)
 CROSS JOIN generate_series(-1,1) delta`)
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(tx)
	check := func(offset int) {
		rows, err := q.RuntimeDeadlines(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Name == "payment_outbox" {
				var ok bool
				if err := tx.QueryRow(ctx, "SELECT $1::timestamptz = now()+$2::int * interval '1 microsecond'", r.DueAt, offset).Scan(&ok); err != nil || !ok {
					t.Errorf("wrong next expiry %v %v", r, err)
				}
				return
			}
		}
		t.Fatal("missing checkout deadline")
	}
	check(-1)
	ids, err := q.LockAbandonedProviderOrders(ctx)
	if err != nil || len(ids) != 4 {
		t.Errorf("locked %v %v", ids, err)
	}
	var all []int64
	if err := tx.QueryRow(ctx, "SELECT array_agg(id) FROM commerce.orders").Scan(&all); err != nil {
		t.Fatal(err)
	}
	ids, err = q.CancelUnattemptedProviderOrders(ctx, all)
	if err != nil || len(ids) != 4 {
		t.Fatalf("cancelled %v %v", ids, err)
	}
	check(1)
}
