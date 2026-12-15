package paymentoutbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tabcommerce.io/platform/pgtest"
)

// An unresolved recheck comes back after a minute, then after twice as long
// each turn up to fifteen minutes, and never sooner than a provider asked.
func TestUnresolvedRecheckBacksOff(t *testing.T) {
	f, s := setup(t)
	ctx := t.Context()
	ref := f.produce(t, uuid.New(), "payment.recheck", "refund-1", true)
	offline := errors.New("payments unreachable")
	var answer error
	s.Recheck = func(context.Context, Args, string) error { return answer }
	for i, c := range []struct {
		answer error
		want   int
	}{
		{offline, 60}, {nil, 120}, {offline, 240}, {offline, 480}, {offline, 900}, {nil, 900},
		{RetryAfter(2 * time.Hour), 7200}, {RetryAfter(30 * time.Second), 900}, {RetryAfter(48 * time.Hour), 86400},
	} {
		answer = c.answer
		f.exec(t, `UPDATE payment_outbox SET due_at=now() WHERE event_id=$1`, ref.EventID)
		if ok, err := s.Dispatch(ctx); !ok || err != nil {
			t.Fatalf("turn %d: no dispatch: %v %v", i, ok, err)
		}
		if err := s.Work(ctx, f.job(t, ref)); err != nil {
			t.Fatal(err)
		}
		var state string
		var wait float64
		var attempts int
		if err := f.db.QueryRow(ctx, `SELECT state,extract(epoch FROM due_at-now())::float8,recheck_attempts FROM payment_outbox WHERE event_id=$1`, ref.EventID).Scan(&state, &wait, &attempts); err != nil {
			t.Fatal(err)
		}
		// A reply without the payments role's durable result is not an ACK either.
		if state != "ready" || attempts != i+1 || wait > float64(c.want) || wait < float64(c.want-5) {
			t.Fatalf("turn %d: state=%s attempts=%d next turn in %.0fs, want %ds", i, state, attempts, wait, c.want)
		}
	}
	// The durable result ends the fact whatever its history.
	answer = nil
	f.exec(t, `UPDATE payment_outbox SET due_at=now() WHERE event_id=$1`, ref.EventID)
	if ok, err := s.Dispatch(ctx); !ok || err != nil {
		t.Fatalf("last dispatch: %v %v", ok, err)
	}
	job := f.job(t, ref)
	s.Recheck = func(context.Context, Args, string) error {
		f.exec(t, `UPDATE payment_outbox SET recheck_resolved=true WHERE event_id=$1`, ref.EventID)
		return nil
	}
	if err := s.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	f.count(t, 1, `SELECT count(*) FROM payment_outbox WHERE event_id=$1 AND state='done'`, ref.EventID)
}

// Payments relays a provider's Retry-After on its 503; only that reply sets a wait.
func TestRecheckClientRelaysTheProvidersWait(t *testing.T) {
	db := pgtest.Pool(t)
	status, header := http.StatusServiceUnavailable, "120"
	payments := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if header != "" {
			w.Header().Set("Retry-After", header)
		}
		w.WriteHeader(status)
	}))
	defer payments.Close()
	drive, err := RecheckClient(strings.TrimPrefix(payments.URL, "http://"), db)
	if err != nil {
		t.Fatal(err)
	}
	ref := Args{StoreID: uuid.New(), EventID: uuid.New(), Digest: strings.Repeat("0", 64)}
	var wait RetryAfter
	if err := drive(t.Context(), ref, uuid.NewString()); !errors.As(err, &wait) || time.Duration(wait) != 2*time.Minute {
		t.Fatalf("relayed wait: %v", err)
	}
	for _, header = range []string{"", "0", "-5", "soon", "Mon, 07 Dec 2026 00:00:00 GMT"} {
		if err := drive(t.Context(), ref, uuid.NewString()); err == nil || errors.As(err, &wait) {
			t.Fatalf("Retry-After %q: %v", header, err)
		}
	}
	status, header = http.StatusForbidden, "120"
	if err := drive(t.Context(), ref, uuid.NewString()); err == nil || errors.As(err, &wait) {
		t.Fatalf("a refused wake carries no wait: %v", err)
	}
	status = http.StatusNoContent
	if err := drive(t.Context(), ref, uuid.NewString()); err != nil {
		t.Fatalf("accepted wake: %v", err)
	}
}
