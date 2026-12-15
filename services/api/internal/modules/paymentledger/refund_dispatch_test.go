package paymentledger

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	p "tabcommerce.io/platform/payments"
)

type lostRefund struct {
	a               p.Attempt
	c               p.RefundClaim
	writes          atomic.Int32
	posted, release chan struct{}
	preflight       func() error
}

func (f *lostRefund) Refund(ctx context.Context, a p.Attempt, c p.RefundClaim, start p.StartRefund) (string, error) {
	if f.preflight != nil {
		if err := f.preflight(); err != nil {
			return "", err
		}
	}
	if err := start(); err != nil {
		return "", err
	}
	if a != f.a || c != f.c || f.writes.Add(1) != 1 {
		return "", p.ErrMismatch
	}
	close(f.posted)
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-f.release:
		return "", p.ErrUnknown
	}
}
func (f *lostRefund) RecoverRefund(_ context.Context, a p.Attempt, c p.RefundClaim) (p.RefundObservation, error) {
	if a != f.a || c != f.c {
		return p.RefundObservation{}, p.ErrMismatch
	}
	select {
	case <-f.release:
		return p.RefundObservation{Amount: c.Amount, Reference: "REFA", State: p.RefundPending}, nil
	default:
		return p.RefundObservation{}, p.ErrUnknown
	}
}
func (f *lostRefund) LookupRefund(_ context.Context, a p.Attempt, c p.RefundClaim, ref string) (p.RefundObservation, error) {
	if a != f.a || c != f.c || ref != "REFA" {
		return p.RefundObservation{}, p.ErrMismatch
	}
	return p.RefundObservation{Amount: c.Amount, Reference: ref, State: p.RefundSucceeded}, nil
}

func seedDispatchGrant(t *testing.T, db *pgxpool.Pool, r RefundRequest) {
	t.Helper()
	_, err := db.Exec(t.Context(), `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed)
		SELECT provider,mode,connection_generation,source,merchant,'fixture' FROM commerce.payment_captures WHERE id=$1`, r.Receipt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), `DELETE FROM commerce.payment_grants`); err != nil {
			t.Error(err)
		}
	})
}

func TestRefundDispatchRecoversOriginalCapture(t *testing.T) {
	db, r := captureFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := db.Exec(ctx, `UPDATE commerce.payment_captures SET provider='paypal',source='old_woo', merchant='MERCHANT',connection_generation=9,payment_reference='CAPA',provider_order='ORDERA' WHERE id=$1`, r.Receipt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	m := p.Merchant{Store: r.Store.String(), Source: "old_woo", Provider: "paypal", Mode: "test", Account: "MERCHANT", Generation: 9}
	f := &lostRefund{a: p.Attempt{Merchant: m, Checkout: "purchase", Revision: 2, Number: 1, Amount: p.Money{Currency: "USD", Minor: 1088}}, c: p.RefundClaim{Order: "ORDERA", Payment: "CAPA", Command: r.Command.String(), Amount: p.Money{Currency: "USD", Minor: 644}}, posted: make(chan struct{}), release: make(chan struct{})}
	resolve := func(_ context.Context, merchant p.Merchant) (RefundProvider, error) {
		if merchant != m {
			return nil, p.ErrMismatch
		}
		return f, nil
	}
	drive := func() error { return DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve) }
	if err := DispatchRefund(ctx, db, uuid.New(), r.Receipt, r.Command, nil); !errors.Is(err, ErrRefundConflict) {
		t.Fatalf("wrong store: %v", err)
	}
	f.preflight = func() error { return p.ErrUnknown } // GET timed out: the original POST was not attempted.
	if err := drive(); !errors.Is(err, p.ErrUnknown) {
		t.Fatal(err)
	}
	f.preflight = nil
	if err := drive(); !errors.Is(err, p.ErrUnknown) || f.writes.Load() != 0 {
		t.Fatalf("merchant grant missing at dispatch: %v", err)
	}
	seedDispatchGrant(t, db, r)
	result := make(chan error, 1)
	go func() { result <- drive() }()
	select {
	case <-f.posted:
	case err := <-result:
		t.Fatalf("first dispatch did not reach original capture: %v", err)
	}
	// The provider is still busy. Another process must be able to read without
	// waiting on a transaction or sending a second mutation.
	err = drive()
	close(f.release)
	if first := <-result; !errors.Is(err, p.ErrUnknown) || !errors.Is(first, p.ErrUnknown) {
		t.Fatalf("in-flight or lost write treated as definite: concurrent=%v first=%v", err, first)
	}
	for _, want := range []string{"pending", "confirmed"} {
		if err := drive(); err != nil {
			t.Fatal(err)
		}
		got, err := ClaimRefund(ctx, db, r)
		if err != nil || got.State != want {
			t.Fatalf("original balance: %+v %v, want %s", got, err, want)
		}
	}
	if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, nil); err != nil || f.writes.Load() != 1 {
		t.Fatalf("terminal replay: %v, writes %d", err, f.writes.Load())
	}
}

func TestRefundDispatchRequiresCurrentOriginalGrantAfterPreflight(t *testing.T) {
	for name, change := range map[string]string{
		"revoked": `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked'`,
		"refused": `UPDATE commerce.payment_grants SET sealed=NULL,ended='provider_refused'`,
	} {
		t.Run(name, func(t *testing.T) {
			db, r := captureFixture(t)
			seedDispatchGrant(t, db, r)
			ctx := t.Context()
			if _, err := ClaimRefund(ctx, db, r); err != nil {
				t.Fatal(err)
			}
			f := &lostRefund{preflight: func() error { _, err := db.Exec(ctx, change); return err }}
			err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, func(context.Context, p.Merchant) (RefundProvider, error) { return f, nil })
			var started bool
			if !errors.Is(err, p.ErrUnknown) || db.QueryRow(ctx, `SELECT dispatch_started FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&started) != nil || started {
				t.Fatalf("original grant %s during provider preflight: dispatch_started=%v err=%v", name, started, err)
			}
		})
	}
}

// A grant generation is never re-enrolled. Once it is revoked or refused, an intent
// that never reached the provider can only fail; keeping it pending would block
// recording an external refund on the same receipt forever.
func TestUnsentRefundFailsWhenOriginalGrantIsGone(t *testing.T) {
	denied := func(context.Context, p.Merchant) (RefundProvider, error) { return nil, p.ErrUnauthorized }
	state := func(t *testing.T, db *pgxpool.Pool, r RefundRequest) (s string) {
		t.Helper()
		if err := db.QueryRow(t.Context(), `SELECT state FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for name, change := range map[string]string{
		"revoked": `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked'`,
		"refused": `UPDATE commerce.payment_grants SET sealed=NULL,ended='provider_refused'`,
	} {
		t.Run(name, func(t *testing.T) {
			db, r := captureFixture(t)
			seedDispatchGrant(t, db, r)
			ctx := t.Context()
			if _, err := ClaimRefund(ctx, db, r); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, change); err != nil {
				t.Fatal(err)
			}
			if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, denied); err != nil || state(t, db, r) != "failed" {
				t.Fatalf("unsent refund kept its claim after the grant was %s: %s %v", name, state(t, db, r), err)
			}
			external := r
			external.Command, external.ExternalReference = uuid.New(), "cash-returned"
			if b, err := ClaimRefund(ctx, db, external); err != nil || b.State != "confirmed" || b.PriorRefunded != 0 {
				t.Fatalf("external record after abandoned online intent: %+v %v", b, err)
			}
		})
	}
	for name, change := range map[string]string{
		// The POST may have been sent: only the provider can say what happened.
		"dispatch started":   `UPDATE commerce.payment_refunds SET dispatch_started=true`,
		"enrollment pending": `UPDATE commerce.payment_grants SET sealed=NULL,enrollment_pending=true`,
		"live grant":         `SELECT 1`,
		"no grant row":       `DELETE FROM commerce.payment_grants`,
	} {
		t.Run(name, func(t *testing.T) {
			db, r := captureFixture(t)
			seedDispatchGrant(t, db, r)
			ctx := t.Context()
			if _, err := ClaimRefund(ctx, db, r); err != nil {
				t.Fatal(err)
			}
			if name == "dispatch started" {
				if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked'`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Exec(ctx, change); err != nil {
				t.Fatal(err)
			}
			if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, denied); !errors.Is(err, p.ErrUnauthorized) || state(t, db, r) != "pending" {
				t.Fatalf("%s: abandoned a refund without proof it was unsent and unsendable: %s %v", name, state(t, db, r), err)
			}
		})
	}
}

// scriptedRefund answers the write with one fixed error, before or after the
// dispatch fence. It has nothing to recover: no refund exists at the provider.
type scriptedRefund struct {
	fenced bool
	err    error
}

func (f scriptedRefund) Refund(_ context.Context, _ p.Attempt, _ p.RefundClaim, start p.StartRefund) (string, error) {
	if f.fenced {
		if err := start(); err != nil {
			return "", err
		}
	}
	return "", f.err
}
func (scriptedRefund) RecoverRefund(context.Context, p.Attempt, p.RefundClaim) (p.RefundObservation, error) {
	return p.RefundObservation{}, p.ErrUnknown
}
func (scriptedRefund) LookupRefund(context.Context, p.Attempt, p.RefundClaim, string) (p.RefundObservation, error) {
	return p.RefundObservation{}, p.ErrUnknown
}

// An online refund the provider will never carry out must not hold the receipt:
// facts that disagree before anything was sent, and the provider's own refusal
// of the write, both end the intent. Anything that may have been sent stays.
func TestUndeliverableRefundReleasesItsClaim(t *testing.T) {
	state := func(t *testing.T, db *pgxpool.Pool, r RefundRequest) (s string) {
		t.Helper()
		if err := db.QueryRow(t.Context(), `SELECT state FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	for name, c := range map[string]struct {
		provider scriptedRefund
		released bool
	}{
		"provider facts disagree before sending": {scriptedRefund{false, p.ErrMismatch}, true},
		"provider refused the write":             {scriptedRefund{true, p.ErrRefused}, true},
		"answer disagrees after sending":         {scriptedRefund{true, p.ErrMismatch}, false},
		"no answer after sending":                {scriptedRefund{true, p.ErrUnknown}, false},
		"unreadable before sending":              {scriptedRefund{false, p.ErrUnknown}, false},
		"open dispute before sending":            {scriptedRefund{false, p.ErrInvalid}, false},
		"refusal without a fence":                {scriptedRefund{false, p.ErrRefused}, false},
		"rate limited after sending":             {scriptedRefund{true, p.Deferred{}}, false},
		"rate limited before sending":            {scriptedRefund{false, p.Deferred{}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			db, r := captureFixture(t)
			seedDispatchGrant(t, db, r)
			ctx := t.Context()
			if _, err := ClaimRefund(ctx, db, r); err != nil {
				t.Fatal(err)
			}
			resolve := func(context.Context, p.Merchant) (RefundProvider, error) { return c.provider, nil }
			err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve)
			external := r
			external.Command, external.ExternalReference = uuid.New(), "cash-returned"
			if !c.released {
				if !errors.Is(err, c.provider.err) || state(t, db, r) != "pending" {
					t.Fatalf("intent that may still complete: %s %v", state(t, db, r), err)
				}
				if _, err := ClaimRefund(ctx, db, external); !errors.Is(err, ErrRefundConflict) {
					t.Fatalf("second claim beside a live intent: %v", err)
				}
				return
			}
			if err != nil || state(t, db, r) != "failed" {
				t.Fatalf("undeliverable intent kept its claim: %s %v", state(t, db, r), err)
			}
			// A later pass has nothing left to send or read.
			if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve); err != nil || state(t, db, r) != "failed" {
				t.Fatalf("ended intent moved: %s %v", state(t, db, r), err)
			}
			if b, err := ClaimRefund(ctx, db, external); err != nil || b.State != "confirmed" || b.PriorRefunded != 0 {
				t.Fatalf("external record after the ended intent: %+v %v", b, err)
			}
		})
	}
}

// rateLimitedRefund answers each send with the next scripted answer, then with
// a refund. It records what every send carried and every read.
type rateLimitedRefund struct {
	answers []error
	// Once every scripted answer was given, the adapter's own read of the
	// original payment disagrees before the fence is asked for.
	preflight error
	// Or the adapter finds the refund an earlier send made after all, and
	// adopts it instead of sending.
	found string
	// Runs while the adapter is looking, before it answers that it found one.
	whileLooking func()
	// The read of a known refund fails.
	lookup   error
	lookups  int
	sends    []string // commands
	attempts []p.Attempt
	claims   []p.RefundClaim
	reads    int
}

func (f *rateLimitedRefund) Refund(_ context.Context, a p.Attempt, c p.RefundClaim, start p.StartRefund) (string, error) {
	if f.preflight != nil && len(f.sends) >= len(f.answers) {
		return "", f.preflight
	}
	if f.found != "" && len(f.sends) >= len(f.answers) {
		if f.whileLooking != nil {
			f.whileLooking()
		}
		return f.found, nil
	}
	if err := start(); err != nil {
		return "", err
	}
	f.sends, f.attempts, f.claims = append(f.sends, c.Command), append(f.attempts, a), append(f.claims, c)
	if n := len(f.sends); n <= len(f.answers) {
		return "", f.answers[n-1]
	}
	return "REFA", nil
}
func (f *rateLimitedRefund) RecoverRefund(context.Context, p.Attempt, p.RefundClaim) (p.RefundObservation, error) {
	f.reads++
	return p.RefundObservation{}, p.ErrUnknown
}
func (f *rateLimitedRefund) LookupRefund(_ context.Context, _ p.Attempt, c p.RefundClaim, ref string) (p.RefundObservation, error) {
	f.lookups++
	if f.lookup != nil {
		return p.RefundObservation{}, f.lookup
	}
	return p.RefundObservation{Amount: c.Amount, Reference: ref, State: p.RefundSucceeded}, nil
}

// A rate limit is not a refusal. The provider created nothing, so the intent
// keeps its claim and the same request goes out again, no sooner than asked.
func TestRateLimitedRefundKeepsItsClaimAndSendsAgain(t *testing.T) {
	db, r := captureFixture(t)
	seedDispatchGrant(t, db, r)
	ctx := t.Context()
	if _, err := ClaimRefund(ctx, db, r); err != nil {
		t.Fatal(err)
	}
	f := &rateLimitedRefund{answers: []error{p.Deferred{}, p.Deferred{After: time.Hour}}}
	// An adapter derives its idempotency key from the attempt and the command,
	// so every send must hand it the capture's attempt and this intent's claim.
	attempt := p.Attempt{Merchant: p.Merchant{Store: r.Store.String(), Source: "woo-old:3", Provider: "stripe", Mode: "test", Account: "acct_" + r.Store.String(), Generation: 1}, Checkout: "purchase", Revision: 2, Number: 1, Amount: p.Money{Currency: "USD", Minor: 1088}}
	claim := p.RefundClaim{Payment: "pi_1", Command: r.Command.String(), Amount: p.Money{Currency: "USD", Minor: 644}}
	resolve := func(_ context.Context, m p.Merchant) (RefundProvider, error) {
		if m != attempt.Merchant {
			return nil, p.ErrMismatch
		}
		return f, nil
	}
	drive := func() (time.Duration, error) {
		err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve)
		var wait p.Deferred
		if errors.As(err, &wait) && !errors.Is(err, p.ErrUnknown) {
			t.Fatalf("a deferral is an unknown outcome to callers that do not read it: %v", err)
		}
		return wait.After, err
	}
	pending := func(step string, sends int) {
		t.Helper()
		var state string
		if err := db.QueryRow(ctx, `SELECT state FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&state); err != nil || state != "pending" || len(f.sends) != sends {
			t.Fatalf("%s: state=%s sends=%d, want pending/%d (%v)", step, state, len(f.sends), sends, err)
		}
		external := r
		external.Command, external.ExternalReference = uuid.New(), "cash-returned"
		if _, err := ClaimRefund(ctx, db, external); !errors.Is(err, ErrRefundConflict) {
			t.Fatalf("%s: second claim beside a deferred intent: %v", step, err)
		}
	}
	if _, err := drive(); !errors.As(err, new(p.Deferred)) {
		t.Fatalf("first send: %v", err)
	}
	pending("rate limited without a wait", 1)
	// The provider named no wait: the next turn sends again and is told an hour.
	if wait, err := drive(); !errors.As(err, new(p.Deferred)) || wait != time.Hour {
		t.Fatalf("second send: wait=%s err=%v", wait, err)
	}
	pending("rate limited for an hour", 2)
	// Inside the hour nothing is sent or read; the caller learns what is left.
	if wait, err := drive(); !errors.As(err, new(p.Deferred)) || wait <= 59*time.Minute || wait > time.Hour || f.reads != 0 {
		t.Fatalf("early turn: wait=%s reads=%d err=%v", wait, f.reads, err)
	}
	pending("early turn", 2)
	// The store has since reconnected under another account. Every later turn
	// still belongs to the grant on the capture.
	if _, err := db.Exec(ctx, `INSERT INTO commerce.payment_grants(provider,mode,generation,source,merchant,sealed) VALUES('stripe','test',2,'woo-new:4','acct_reconnected','fixture')`); err != nil {
		t.Fatal(err)
	}
	// The wait is over, but an unfinished enrollment is not the end of the
	// original grant, and the usable newer one does not stand in for it.
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed=NULL,enrollment_pending=true WHERE generation=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_refunds SET resend_after=now()-interval '1 second' WHERE command_id=$1`, r.Command); err != nil {
		t.Fatal(err)
	}
	if _, err := drive(); !errors.Is(err, p.ErrUnknown) {
		t.Fatalf("turn without a usable grant: %v", err)
	}
	pending("grant unavailable while deferred", 2)
	if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed='fixture',enrollment_pending=false WHERE generation=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := drive(); err != nil {
		t.Fatalf("send after the wait: %v", err)
	}
	got, err := ClaimRefund(ctx, db, r)
	if err != nil || got.State != "confirmed" || len(f.sends) != 3 {
		t.Fatalf("after the wait: %+v sends=%d %v", got, len(f.sends), err)
	}
	for i := range f.sends {
		// Only a send that repeats a rate-limited one says so, for an adapter
		// whose key may have lapsed by then.
		claim.Resend = i > 0
		if f.attempts[i] != attempt || f.claims[i] != claim {
			t.Fatalf("send %d was another request: %+v %+v", i, f.attempts[i], f.claims[i])
		}
	}
}

// A deferred intent ends as an unsent one does: on the provider's own refusal of
// the next send, or when the original grant is gone for good. An answer that
// never came leaves only reads, never another send.
func TestDeferredRefundEndsOnlyWithProof(t *testing.T) {
	for name, c := range map[string]struct {
		second       error
		preflight    error
		found        string
		revoke       bool
		state        string
		sends, reads int
	}{
		"refused on the next send":          {second: p.ErrRefused, state: "failed", sends: 2},
		"no answer to the next send":        {second: p.ErrUnknown, state: "pending", sends: 2, reads: 1},
		"original grant revoked while held": {revoke: true, state: "failed", sends: 1},
		// The merchant refunded at the provider during the wait: the resend is
		// never sent, and nothing this intent sent created a refund.
		"provider facts changed while held": {preflight: p.ErrMismatch, state: "failed", sends: 1},
		// The same disagreement after the fence may follow a refund that landed.
		"answer disagrees after the next send": {second: p.ErrMismatch, state: "pending", sends: 2, reads: 1},
		// The rate-limited send made a refund after all: it is adopted, not sent again.
		"first send found at the provider": {found: "REFA", state: "confirmed", sends: 1},
		// The adapter could not tell whether it did: nothing is sent and nothing ends.
		"first send could not be looked for": {preflight: p.ErrUnknown, state: "pending", sends: 1},
	} {
		t.Run(name, func(t *testing.T) {
			db, r := captureFixture(t)
			seedDispatchGrant(t, db, r)
			ctx := t.Context()
			if _, err := ClaimRefund(ctx, db, r); err != nil {
				t.Fatal(err)
			}
			f := &rateLimitedRefund{answers: []error{p.Deferred{}, c.second}, preflight: c.preflight, found: c.found}
			if c.preflight != nil || c.found != "" {
				f.answers = f.answers[:1]
			}
			resolve := func(context.Context, p.Merchant) (RefundProvider, error) { return f, nil }
			if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve); !errors.As(err, new(p.Deferred)) {
				t.Fatalf("first send: %v", err)
			}
			if c.revoke {
				if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked'`); err != nil {
					t.Fatal(err)
				}
			}
			// Two more turns: the second must find nothing left to send.
			for range 2 {
				if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve); c.state != "pending" && err != nil || c.state == "pending" && !errors.Is(err, p.ErrUnknown) && !(c.second != nil && errors.Is(err, c.second)) {
					t.Fatal(err)
				}
			}
			var state, reference string
			if err := db.QueryRow(ctx, `SELECT state,COALESCE(refund_reference,'') FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&state, &reference); err != nil || state != c.state || reference != c.found || len(f.sends) != c.sends || f.reads < c.reads {
				t.Fatalf("state=%s reference=%q sends=%d reads=%d, want %s/%q/%d/at least %d (%v)", state, reference, len(f.sends), f.reads, c.state, c.found, c.sends, c.reads, err)
			}
			if c.state == "confirmed" {
				return
			}
			external := r
			external.Command, external.ExternalReference = uuid.New(), "cash-returned"
			b, err := ClaimRefund(ctx, db, external)
			if c.state == "failed" && (err != nil || b.State != "confirmed") || c.state == "pending" && !errors.Is(err, ErrRefundConflict) {
				t.Fatalf("external record beside a %s intent: %+v %v", c.state, b, err)
			}
		})
	}
}

// A refund found before a resend is adopted without the fence, so only the
// intent's own state stands between its reference and a row that has ended.
func TestAdoptedRefundIsKeptOnlyOnAnOpenIntent(t *testing.T) {
	for name, c := range map[string]struct {
		lookup           error
		ended, adopted   bool
		state, reference string
		want             error
		lookups          int
	}{
		// The reference is kept before the refund is read, so a failed read loses nothing.
		"its read fails": {lookup: p.ErrUnknown, state: "pending", reference: "REFA", want: p.ErrUnknown, lookups: 1},
		// The original grant was revoked while this turn was looking, and another
		// turn released the claim: the ended intent does not take the reference,
		// and the refund is not read into it either.
		"the intent ended while the adapter looked": {ended: true, state: "failed", want: ErrRefundConflict},
		// Another turn adopted and confirmed the same refund meanwhile: this
		// turn found nothing new and is not a conflict.
		"another turn adopted it while the adapter looked": {adopted: true, state: "confirmed", reference: "REFA", lookups: 2},
	} {
		t.Run(name, func(t *testing.T) {
			db, r := captureFixture(t)
			seedDispatchGrant(t, db, r)
			ctx := t.Context()
			if _, err := ClaimRefund(ctx, db, r); err != nil {
				t.Fatal(err)
			}
			f := &rateLimitedRefund{answers: []error{p.Deferred{}}, found: "REFA", lookup: c.lookup}
			resolve := func(context.Context, p.Merchant) (RefundProvider, error) { return f, nil }
			if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve); !errors.As(err, new(p.Deferred)) {
				t.Fatalf("first send: %v", err)
			}
			if c.ended || c.adopted {
				f.whileLooking = func() {
					f.whileLooking = nil
					if c.ended {
						if _, err := db.Exec(ctx, `UPDATE commerce.payment_grants SET sealed=NULL,ended='owner_revoked'`); err != nil {
							t.Error(err)
						}
					}
					if err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve); err != nil {
						t.Errorf("the other turn: %v", err)
					}
				}
			}
			err := DispatchRefund(ctx, db, r.Store, r.Receipt, r.Command, resolve)
			var state, reference string
			if scanErr := db.QueryRow(ctx, `SELECT state,COALESCE(refund_reference,'') FROM commerce.payment_refunds WHERE command_id=$1`, r.Command).Scan(&state, &reference); scanErr != nil || !errors.Is(err, c.want) || state != c.state || reference != c.reference || len(f.sends) != 1 || f.lookups != c.lookups {
				t.Fatalf("err=%v state=%s reference=%q sends=%d lookups=%d, want %v/%s/%q/1/%d (%v)", err, state, reference, len(f.sends), f.lookups, c.want, c.state, c.reference, c.lookups, scanErr)
			}
		})
	}
}
