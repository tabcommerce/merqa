package replenishment

import (
	"context"
	"crypto/ed25519"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "tabcommerce.io/domain/commerce/replenishment"
	"tabcommerce.io/domain/payments"
	"tabcommerce.io/platform/email"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

type fixture struct {
	*testing.T
	*Worker
	db           *pgxpool.Pool
	store        uuid.UUID
	sent, placed atomic.Int32
}

func (f *fixture) exec(s string) {
	f.Helper()
	if _, err := f.db.Exec(f.Context(), s); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) expect(want string) {
	f.Helper()
	var state string
	if err := f.db.QueryRow(f.Context(), `SELECT status||'/'||block_reason FROM commerce.purchase_cycles ORDER BY cycle DESC LIMIT 1`).Scan(&state); err != nil || state != want {
		f.Fatalf("state %q, expected %q: %v", state, want, err)
	}
}

func (f *fixture) sweep() {
	f.Helper()
	if err := f.Sweep(f.Context()); err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) due() {
	f.Helper()
	f.exec(`UPDATE commerce.purchase_contracts SET next_due_at=now()-interval '5 seconds';
 UPDATE commerce.purchase_cycles SET due_at=now()-interval '5 seconds',notice_at=now()-interval '80 hours',next_check_at=now() WHERE cycle=2`)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := pgtest.Pool(t)
	f := &fixture{T: t, db: db, store: pgtest.Store(t, db)}
	f.exec(`UPDATE commerce.purchase_settings SET charging=true,notices=true;
 INSERT INTO commerce.customers(id,email) VALUES(789,'buyer@example.test');
 INSERT INTO commerce.purchase_plans(product_id,market_id,currency) VALUES(88,'us','USD');
 INSERT INTO commerce.purchase_plan_versions(plan_id,version,weeks,discount_bps,shipping_method,terms)
 SELECT id,1,4,1000,'standard','terms' FROM commerce.purchase_plans;
 INSERT INTO commerce.purchase_contracts(customer_id,plan_id,plan_version,quantity,address,timezone,anchor_date,local_time,weeks,status,next_due_at)
 SELECT 789,id,1,1,'{}','America/New_York',current_date,'09:00',4,'active',now()+interval '95 hours' FROM commerce.purchase_plans;
 INSERT INTO commerce.recurring_authorizations(contract_id,version,terms,locale,unit_cap,shipping_cap,total_cap)
 SELECT id,1,'terms','en',3599,500,4200 FROM commerce.purchase_contracts;
 INSERT INTO commerce.purchase_cycles(contract_id,cycle,due_at,contract_version,authorization_version,status)
 SELECT id,1,now()-interval '24 days',1,1,'paid' FROM commerce.purchase_contracts`)
	f.Worker = &Worker{DB: roletest.Committed(t, db, "../../../../../db/roles/jobs.sql", "renewjobs_"), Key: ed25519.NewKeyFromSeed(make([]byte, 32))}
	f.Send = func(ctx context.Context, n Notice) (string, error) {
		f.sent.Add(1)
		return "mail-123", nil
	}
	f.Renewal = func(ctx context.Context, tx pgx.Tx, id uuid.UUID, cycle int32, place bool) (domain.Result, error) {
		checkout := uuid.New()
		if place {
			f.placed.Add(1)
		}
		return domain.Result{Quote: domain.Quote{Unit: 3300, Shipping: 200, Tax: 5, Total: 3505, Currency: "USD"}, Order: 19001, Checkout: checkout,
			Intent: payments.CheckoutIntent{Store: f.store, Checkout: checkout.String(), Change: uuid.New(), Prepare: uuid.New(), Attempt: 1, Revision: 1, Provider: "stripe", Mode: "test"}}, nil
	}
	return f
}

func TestNoticeThenSignedRenewalOnce(t *testing.T) {
	f := newFixture(t)
	f.sweep()
	f.sweep()
	f.expect("notified/")
	if f.placed.Load() != 0 || f.sent.Load() != 1 {
		t.Fatal("notice had purchase side effects or was sent twice")
	}
	f.due()
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- f.Sweep(t.Context()) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	f.expect("pending/")
	if f.placed.Load() != 1 {
		t.Fatal("duplicate order")
	}
	var id uuid.UUID
	var due time.Time
	var intent, quote []byte
	if err := f.db.QueryRow(t.Context(), `SELECT contract_id,intent,quote,due_at FROM commerce.purchase_cycles WHERE cycle=2`).Scan(&id, &intent, &quote, &due); err != nil {
		t.Fatal(err)
	}
	if _, err := payments.VerifyRenewal(f.Key.Public().(ed25519.PublicKey), intent, id, 2, 1, 1, 19001, quote, due); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE commerce.purchase_cycles SET status='paid',next_check_at=now() WHERE cycle=2")
	f.sweep()
	f.sweep()
	var advanced bool
	if err := f.db.QueryRow(t.Context(), "SELECT next_due_at BETWEEN now()+interval '27 days' AND now()+interval '29 days' FROM commerce.purchase_contracts").Scan(&advanced); err != nil || !advanced {
		t.Fatal("did not advance", err)
	}
}

func TestRenewalMailAndOutageFailures(t *testing.T) {
	for _, tc := range []struct{ name, sql, want string }{
		{"late", "UPDATE commerce.purchase_contracts SET next_due_at=now()+interval '71 hours'", "notice_late"},
		{"offline", "UPDATE commerce.purchase_contracts SET next_due_at=now()-interval '7 hours'", "missed_window"},
		{"no_receipt", "", "notice_failed"},
		{"rise", "", "quote_changed"},
		{"stop", "UPDATE commerce.purchase_settings SET charging=false", "charging_stopped"},
		{"bounce", "INSERT INTO email_suppressions(address,reason) VALUES('buyer@example.test','bounced')", "notice_suppressed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			switch tc.name {
			case "no_receipt":
				f.Send = func(context.Context, Notice) (string, error) { return "", nil }
			case "rise", "stop", "bounce":
				f.sweep()
				f.due()
			}
			if tc.name == "rise" {
				base := f.Renewal
				f.Renewal = func(ctx context.Context, tx pgx.Tx, id uuid.UUID, cycle int32, place bool) (domain.Result, error) {
					r, e := base(ctx, tx, id, cycle, place)
					r.Quote.Total++
					_, err := tx.Exec(ctx, "UPDATE commerce.purchase_contracts SET version=99")
					if err != nil {
						return r, err
					}
					return r, e
				}
			}
			if tc.sql != "" {
				f.exec(tc.sql)
			}
			f.sweep()
			f.sweep()
			f.expect("blocked/" + tc.want)
			var v int64
			if err := f.db.QueryRow(t.Context(), "SELECT version FROM commerce.purchase_contracts").Scan(&v); err != nil || v != 2 {
				t.Fatal("unexpected contract version or leaked order write", v, err)
			}
		})
	}
}

func TestShortageRechecksNeverCharge(t *testing.T) {
	f := newFixture(t)
	f.sweep()
	f.due()
	f.Renewal = func(ctx context.Context, tx pgx.Tx, id uuid.UUID, cycle int32, place bool) (domain.Result, error) {
		return domain.Result{}, domain.ErrStock
	}
	f.sweep()
	f.expect("blocked/shortage")
	for _, age := range []string{"25", "73"} {
		f.exec("UPDATE commerce.purchase_contracts SET next_due_at=now()-interval '" + age + " hours';UPDATE commerce.purchase_cycles SET next_check_at=now(),due_at=now()-interval '" + age + " hours' WHERE cycle=2")
		f.sweep()
	}
	f.expect("skipped/shortage")
}

func TestNoticeDuringCancellationCannotAuthorize(t *testing.T) {
	f := newFixture(t)
	f.Send = func(ctx context.Context, n Notice) (string, error) {
		f.exec(`UPDATE commerce.purchase_contracts SET status='cancelled',version=version+1;
  UPDATE commerce.purchase_cycles SET status='skipped',next_check_at=NULL WHERE cycle=2;
  INSERT INTO commerce.purchase_events(contract_id,version,kind,actor)
  SELECT id,1,'attention','payments' FROM commerce.purchase_contracts;
  INSERT INTO commerce.purchase_events(contract_id,version,kind,actor)
  SELECT id,2,'cancelled','customer' FROM commerce.purchase_contracts`)
		return "stale", nil
	}
	f.sweep()
	f.expect("skipped/")
	f.Send = func(ctx context.Context, n Notice) (string, error) {
		if n.Kind != "cancelled" {
			t.Fatalf("stale message %q", n.Kind)
		}
		f.sent.Add(1)
		return "cancelled", nil
	}
	for range 2 {
		if err := f.Updates(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if f.placed.Load() != 0 || f.sent.Load() != 1 {
		t.Fatal("unexpected order or cancellation count")
	}
}

func TestRetryableNoticeDoesNotBlockRenewal(t *testing.T) {
	f := newFixture(t)
	send := f.Send
	f.Send = func(context.Context, Notice) (string, error) { return "", email.ErrTemporary }
	f.sweep()
	f.sweep()
	f.expect("scheduled/")
	f.Send = send
	f.exec("UPDATE commerce.purchase_cycles SET lease_until=now()-interval '1 second',next_check_at=now() WHERE cycle=2")
	f.sweep()
	f.expect("notified/")
}
