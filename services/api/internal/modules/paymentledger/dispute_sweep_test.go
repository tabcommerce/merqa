package paymentledger

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/api/internal/modules/paymentledger/internal/ledgerdb"
	p "tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/wake"
)

func TestUnchangedDisputeReadPreservesClosedWindow(t *testing.T) {
	db, r := captureFixture(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000002))`); err != nil {
		t.Fatal(err)
	}
	n := ProviderNotice{Provider: "stripe", Mode: "test", Account: "acct_" + r.Store.String(), Payment: "pi_1", Dispute: "dp_won"}
	read := func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
		return map[string]p.DisputeState{"dp_won": p.DisputeCleared}, nil
	}
	if err := RequeryNotifiedDisputes(ctx, db, n, read); err != nil {
		t.Fatal(err)
	}
	if err := ObserveCaptureWindows(ctx, db, r.Store, r.Receipt, closedCard); err != nil {
		t.Fatal(err)
	}
	if err := RequeryNotifiedDisputes(ctx, db, n, read); err != nil {
		t.Fatal(err)
	}
	err := RequeryNotifiedDisputes(ctx, db, n, func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
		return nil, context.DeadlineExceeded
	})
	if !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("webhook timeout is not a dispute decision: %v", err)
	}
	var current bool
	if err := db.QueryRow(ctx, `SELECT dispute_revision=window_revision FROM commerce.payment_captures WHERE id=$1`, r.Receipt).Scan(&current); err != nil || !current {
		t.Fatalf("unchanged decisions invalidated the closed window: %v", err)
	}
}

func TestUnchangedDisputeObservationFencesOlderRelease(t *testing.T) {
	ctx := t.Context()
	db, r := captureFixture(t)
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET disputes='{"dp_1":"open"}',dispute_revision=7 WHERE id=$1`, r.Receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO store_exit(requested_at) VALUES(to_timestamp(0.000002))`); err != nil {
		t.Fatal(err)
	}
	if err := ObserveCaptureWindows(ctx, db, r.Store, r.Receipt, closedCard); err != nil {
		t.Fatal(err)
	}
	n := ProviderNotice{Provider: "stripe", Mode: "test", Account: "acct_" + r.Store.String(), Payment: "pi_1", Dispute: "dp_1"}
	stale := RequeryNotifiedDisputes(ctx, db, n, func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
		older := map[string]p.DisputeState{"dp_1": p.DisputeCleared}
		// The older response is not yet persisted. Another complete GET now
		// confirms the existing open dispute and commits first.
		err := RequeryNotifiedDisputes(ctx, db, n, func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
			return map[string]p.DisputeState{"dp_1": p.DisputeOpen}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return older, nil
	})
	var decision string
	var revision, window int64
	if err := db.QueryRow(ctx, `SELECT disputes->>'dp_1',dispute_revision,window_revision FROM commerce.payment_captures WHERE id=$1`, r.Receipt).Scan(&decision, &revision, &window); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(stale, p.ErrUnknown) || decision != "open" || revision != 7 || window != 7 {
		t.Fatalf("stale release err=%v, retained %s at revision %d, window %d; want ErrUnknown/open/7/7", stale, decision, revision, window)
	}
}

type disputeSlot struct {
	*pgxpool.Pool
	role *pgxpool.Pool
}

func disputeFixture(t *testing.T) (disputeSlot, *ledgerdb.Queries) {
	t.Helper()
	db := pgtest.IsolatedPool(t)
	pgtest.Store(t, db)
	role := roletest.Committed(t, db, "../../../../../db/roles/payments.sql", "merqa_dispute_")
	return disputeSlot{db, role}, ledgerdb.New(role)
}
func (s disputeSlot) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := s.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

type paymentDisputeRead struct {
	RefundProvider
	read func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error)
}

func (r paymentDisputeRead) LookupDisputes(ctx context.Context, a p.Attempt, payment string) (map[string]p.DisputeState, error) {
	return r.read(ctx, a, payment)
}

type orderDisputeRead struct {
	RefundProvider
	read func(context.Context, p.Attempt, string, string) (map[string]p.DisputeState, error)
}

func (r orderDisputeRead) LookupDisputes(ctx context.Context, a p.Attempt, order, capture string) (map[string]p.DisputeState, error) {
	return r.read(ctx, a, order, capture)
}

func TestDisputeSweepRotatesOriginalCaptures(t *testing.T) {
	ctx := t.Context()
	slot, q := disputeFixture(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		slot.exec(t, sql, args...)
	}
	store := pgtest.Store(t, slot.Pool)
	capture := func(provider, payment string, order any, generation int) {
		exec(`INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,provider_order,currency,captured_minor) VALUES($1,'original',$2,8,4,$3,'test',$4,$5,$2,$6,'EUR',105)`, uuid.New(), payment, provider, provider+"-seller", generation, order)
	}
	capture("stripe", "replaced", nil, 1)
	capture("mollie", "revoked", nil, 1)
	capture("mollie", "tr_timeout", nil, 2)
	capture("mollie", "tr_empty", nil, 2)
	capture("paypal", "cap_B", "order_B", 7)
	exec(`INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES('stripe','test',2,'new','stripe-seller','key'),('mollie','test',1,'original','mollie-seller','key'),('mollie','test',2,'original','mollie-seller','key'),('paypal','test',7,'original','paypal-seller','key')`)
	exec(`UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked' WHERE provider='mollie' AND generation=1`)
	lookups := 0
	check := func(ctx context.Context, m p.Merchant, a p.Attempt, payment string) {
		t.Helper()
		if _, bounded := ctx.Deadline(); !bounded || a.Merchant != m || a.Source != "original" || a.Mode != "test" || a.Checkout != payment || a.Revision != 8 || a.Number != 4 || a.Amount != (p.Money{Currency: "EUR", Minor: 105}) {
			t.Fatalf("unbound or unbounded dispute lookup: %v", a)
		}
		exec(`SELECT FROM commerce.payment_captures WHERE payment_reference=$1 FOR UPDATE NOWAIT`, payment)
		lookups++
	}
	resolve := func(_ context.Context, m p.Merchant) (RefundProvider, error) {
		switch {
		case m.Store == store.String() && m.Provider == "mollie" && m.Account == "mollie-seller" && m.Generation == 2:
			return paymentDisputeRead{read: func(ctx context.Context, a p.Attempt, payment string) (map[string]p.DisputeState, error) {
				check(ctx, m, a, payment)
				if payment == "tr_timeout" {
					return nil, context.DeadlineExceeded
				}
				if payment != "tr_empty" {
					t.Fatalf("foreign payment: %s", payment)
				}
				return map[string]p.DisputeState{}, nil
			}}, nil
		case m.Store == store.String() && m.Provider == "paypal" && m.Account == "paypal-seller" && m.Generation == 7:
			return orderDisputeRead{read: func(ctx context.Context, a p.Attempt, order, capture string) (map[string]p.DisputeState, error) {
				check(ctx, m, a, capture)
				if order != "order_B" || capture != "cap_B" {
					t.Fatalf("unbound PayPal order/capture: %s/%s", order, capture)
				}
				return map[string]p.DisputeState{"PP-1": p.DisputeOpen}, nil
			}}, nil
		}
		t.Fatalf("resolved unrelated grant: %+v", m)
		return nil, nil
	}
	// Stripe's only capture belongs to a
	// replaced grant and Mollie's revoked generation is skipped.
	for _, c := range []struct {
		provider string
		turns    []bool
	}{{"stripe", []bool{false}}, {"mollie", []bool{true, true, false}}, {"paypal", []bool{true, false}}} {
		for i, want := range c.turns {
			next, err := disputeSweepTurn(ctx, q, c.provider, resolve)
			var wantErr error
			if want && c.provider == "mollie" {
				wantErr = p.ErrUnknown
			}
			if next != want || !errors.Is(err, wantErr) {
				t.Fatalf("%s turn %d: claimed=%t err=%v, want %t/%v", c.provider, i, next, err, want, wantErr)
			}
		}
	}
	var intact bool
	if err := slot.QueryRow(ctx, `SELECT bool_and(CASE WHEN provider<>'paypal' THEN disputes='{}' AND dispute_revision=0 ELSE disputes='{"PP-1":"open"}' AND dispute_revision=1 END) FROM commerce.payment_captures`).Scan(&intact); err != nil || !intact || lookups != 3 {
		t.Fatalf("capture evidence: intact=%t reads=%d err=%v", intact, lookups, err)
	}
}

func TestDisputeSweepRejectsStaleOrIncompleteRelease(t *testing.T) {
	slot, q := disputeFixture(t)
	ctx := t.Context()
	receipt := uuid.New()
	slot.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,disputes,dispute_revision) VALUES($1,'original','cart',1,1,'stripe','test','seller',1,'pi_old','EUR',105,'{"dp_1":"open"}',1)`, receipt)
	slot.exec(t, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES('stripe','test',1,'original','seller','key')`)
	for _, step := range []struct {
		name string
		seq  int64 // Only successful, complete observations consume a sequence number.
	}{{"stale", 1}, {"unchanged winner", 2}, {"missing ID", 2}, {"missing decision", 2}, {"empty", 2}, {"timeout", 2}, {"complete", 3}, {"unchanged", 4}} {
		tc := step.name
		slot.exec(t, `UPDATE commerce.payment_captures SET dispute_sweep_due_at=now() WHERE id=$1`, receipt)
		resolve := func(context.Context, p.Merchant) (RefundProvider, error) {
			return paymentDisputeRead{read: func(_ context.Context, _ p.Attempt, payment string) (map[string]p.DisputeState, error) {
				if payment != "pi_old" {
					t.Fatalf("read %s instead of original intent", payment)
				}
				switch tc {
				case "stale", "unchanged winner":
					// A newer verified webhook wins while the sweep's provider GET is in flight.
					head, err := q.NotifiedStripeCapture(ctx, ledgerdb.NotifiedStripeCaptureParams{Mode: "test", Merchant: "seller", Payment: payment})
					if err != nil {
						t.Fatal(err)
					}
					err = recordDisputes(ctx, q, ledgerdb.RecordCaptureDisputesParams{ID: head.ID, Revision: head.DisputeRevision, ObservationSeq: head.DisputeObservationSeq}, map[string]p.DisputeState{"dp_1": p.DisputeOpen, "dp_2": p.DisputeLost})
					if err != nil {
						t.Fatal(err)
					}
				case "missing ID":
					return map[string]p.DisputeState{"dp_1": p.DisputeCleared}, nil
				case "missing decision":
					return map[string]p.DisputeState{"dp_1": p.DisputeCleared, "dp_2": ""}, nil
				case "empty":
					return nil, nil
				case "timeout":
					return nil, context.DeadlineExceeded
				}
				return map[string]p.DisputeState{"dp_1": p.DisputeCleared, "dp_2": p.DisputeCleared}, nil
			}}, nil
		}
		next, err := disputeSweepTurn(ctx, q, "stripe", resolve)
		wantErr, wantRev, want := p.ErrUnknown, 2, `{"dp_1":"open","dp_2":"lost"}`
		if tc == "complete" || tc == "unchanged" {
			wantErr, wantRev, want = nil, 3, `{"dp_1":"cleared","dp_2":"cleared"}`
		}
		if !next || !errors.Is(err, wantErr) {
			t.Fatalf("%s: unexpected sweep result: %t, %v", tc, next, err)
		}
		var intact bool
		if err := slot.QueryRow(ctx, `SELECT disputes=$2::jsonb AND dispute_revision=$3 AND dispute_observation_seq=$4 AND captured_minor=105 FROM commerce.payment_captures WHERE id=$1`, receipt, want, wantRev, step.seq).Scan(&intact); err != nil || !intact {
			t.Fatalf("%s: want decisions=%s revision=%d seq=%d and original balance: %v", tc, want, wantRev, step.seq, err)
		}
	}
}

// A provider that never answers must not delay the other providers.
func TestDisputeSweepIsolatesProviders(t *testing.T) {
	ctx := t.Context()
	slot, _ := disputeFixture(t)
	capture := func(provider, payment string, order any) {
		slot.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,provider_order,currency,captured_minor) VALUES($1,'original',$2,8,4,$3,'test',$4,1,$2,$5,'EUR',105)`, uuid.New(), payment, provider, provider+"-seller", order)
	}
	// The Stripe lookup hangs until the sweep stops.
	capture("stripe", "pi_hangs", nil)
	for _, payment := range []string{"tr_a1", "tr_a2", "tr_a3"} {
		capture("mollie", payment, nil)
	}
	capture("mollie", "tr_b", nil)
	capture("paypal", "cap_b", "order_b")
	slot.exec(t, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES
		('stripe','test',1,'original','stripe-seller','key'),
		('mollie','test',1,'original','mollie-seller','key'),('paypal','test',1,'original','paypal-seller','key')`)
	hung, read := make(chan struct{}), make(chan string, 8)
	resolve := func(_ context.Context, m p.Merchant) (RefundProvider, error) {
		switch m.Provider {
		case "stripe":
			return paymentDisputeRead{read: func(ctx context.Context, _ p.Attempt, _ string) (map[string]p.DisputeState, error) {
				close(hung)
				<-ctx.Done()
				return nil, ctx.Err()
			}}, nil
		case "mollie":
			return paymentDisputeRead{read: func(_ context.Context, _ p.Attempt, payment string) (map[string]p.DisputeState, error) {
				read <- payment
				return map[string]p.DisputeState{"chb_" + payment: p.DisputeOpen}, nil
			}}, nil
		}
		return orderDisputeRead{read: func(_ context.Context, _ p.Attempt, _, capture string) (map[string]p.DisputeState, error) {
			read <- capture
			return map[string]p.DisputeState{"PP-1": p.DisputeOpen}, nil
		}}, nil
	}
	scheduler := wake.New(0)
	if err := RegisterDisputeSweep(scheduler, slot.role, resolve, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	run, cancel := context.WithCancel(ctx)
	joined := make(chan struct{})
	go func() { defer close(joined); _ = scheduler.Run(run) }()
	stop := func() { cancel(); <-joined }
	stopped := false
	defer func() {
		if !stopped {
			stop()
		}
	}()
	var mollie []string
	paypal := false
	deadline := time.After(10 * time.Second)
	for len(mollie) < 4 || !paypal {
		select {
		case payment := <-read:
			if payment == "cap_b" {
				paypal = true
			} else {
				mollie = append(mollie, payment)
			}
		case <-deadline:
			t.Fatalf("lookups waited behind a provider that never answers: mollie=%v paypal=%t", mollie, paypal)
		}
	}
	select {
	case <-hung:
	case <-deadline:
		t.Fatal("the hanging provider was never asked")
	}
	// A lookup is answered before its result is written, and stopping cancels a
	// write in flight: wait for the five records, then stop the blocked worker.
	var recorded int
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for recorded != 5 {
		select {
		case <-poll.C:
			if err := slot.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_captures WHERE provider<>'stripe' AND dispute_revision=1`).Scan(&recorded); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatalf("recorded %d of 5 answered lookups", recorded)
		}
	}
	finished := make(chan struct{})
	go func() { stop(); close(finished) }()
	select {
	case <-finished:
		stopped = true
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not join a worker blocked on its provider")
	}
	if err := slot.QueryRow(ctx, `SELECT count(*) FROM commerce.payment_captures WHERE provider='stripe' AND disputes='{}' AND dispute_sweep_due_at>now()`).Scan(&recorded); err != nil || recorded != 1 {
		t.Fatalf("the unanswered receipt lost its place in the rotation: %d %v", recorded, err)
	}
}

func TestDisputeDeadlineWithoutHTTP(t *testing.T) {
	slot, _ := disputeFixture(t)
	pgtest.Store(t, slot.Pool)
	slot.exec(t, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES('stripe','test',1,'original','seller','fixture')`)
	slot.exec(t, `INSERT INTO commerce.payment_captures(id,source,checkout_id,quote_revision,attempt_id,provider,mode,merchant,connection_generation,payment_reference,currency,captured_minor,dispute_sweep_due_at)
 VALUES(gen_random_uuid(),'original','delayed',1,1,'stripe','test','seller',1,'fixture_ref','USD',100,now()+interval '500 milliseconds')`)
	called := make(chan struct{}, 1)
	resolve := func(context.Context, p.Merchant) (RefundProvider, error) {
		return paymentDisputeRead{read: func(context.Context, p.Attempt, string) (map[string]p.DisputeState, error) {
			called <- struct{}{}
			return nil, nil
		}}, nil
	}
	timer := wake.New(0)
	if err := RegisterDisputeSweep(timer, slot.role, resolve, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	joined := make(chan struct{})
	go func() { defer close(joined); _ = timer.Run(ctx) }()
	defer func() { cancel(); <-joined }()
	select {
	case <-called:
	case <-ctx.Done():
		t.Fatal("durable dispute missed its deadline")
	}
}
