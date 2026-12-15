package reconcile

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"tabcommerce.io/api/internal/modules/paymentledger"
	"tabcommerce.io/platform/payments"
	"tabcommerce.io/platform/wake"
)

// "Run now" queues a run from the Admin process. The payment process, which
// alone can read the provider's statement, must start it at once and not at
// its next start or safety probe; and it must go quiet again afterwards.
func TestRequestedRunStartsWhenAdminWakesPaymentProcess(t *testing.T) {
	r, admin, db := fixture(t)
	ctx := t.Context()
	var statements, turns atomic.Int64
	r.Resolve = func(context.Context, payments.Merchant) (payments.StatementReader, error) {
		return statementFunc(func(context.Context, time.Time, time.Time) ([]payments.StatementEntry, error) {
			statements.Add(1)
			return nil, nil
		}), nil
	}
	// The payment process as RunPayments assembles it: one scheduler, the
	// reconciliation turn, and the wake route behind AfterWrite.
	scheduler := wake.New(0)
	if err := scheduler.Register("payment-reconciliation", func(ctx context.Context) (time.Time, error) {
		turns.Add(1)
		return r.Turn(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST "+paymentledger.AdminWakePath, paymentledger.WakeHandler(scheduler.Notify))
	process := httptest.NewServer(scheduler.AfterWrite(mux))
	defer process.Close()
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = scheduler.Run(run) }()
	defer func() { stop(); <-done }()

	completed := func() (n int) {
		t.Helper()
		if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.payment_reconciliation_runs WHERE status='completed'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d completed runs, %d statements, %d turns", what, completed(), statements.Load(), turns.Load())
			}
		}
	}
	// A new account is reconciled on start; the next run is due in a day.
	eventually("startup run", func() bool { return completed() == 1 })
	// The turn after a run looks for the next account, then sleeps.
	idle := func() {
		t.Helper()
		for seen, since := turns.Load(), time.Now(); time.Since(since) < 300*time.Millisecond; time.Sleep(10 * time.Millisecond) {
			if n := turns.Load(); n != seen {
				seen, since = n, time.Now()
			}
		}
	}
	idle()

	// Queued without a wake, the run only waits.
	if err := admin.Request(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(750 * time.Millisecond)
	if completed() != 1 || statements.Load() != 1 {
		t.Fatalf("a run started without any wake: %d completed, %d statements", completed(), statements.Load())
	}

	client, err := paymentledger.NewAdminClient(process.Listener.Addr().String(), base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	admin.Wake = client.Wake
	start := time.Now()
	if err := admin.Request(ctx); err != nil {
		t.Fatal(err)
	}
	eventually("requested run", func() bool { return completed() == 2 })
	t.Logf("request to completed run: %v", time.Since(start))
	if statements.Load() != 2 {
		t.Fatalf("%d statements", statements.Load())
	}

	// Idle again: nothing polls until the next request or the daily run.
	idle()
	settled := turns.Load()
	time.Sleep(1500 * time.Millisecond)
	if n := turns.Load() - settled; n != 0 {
		t.Fatalf("%d turns while idle", n)
	}

	// A payment process that is down does not fail the request: the run stays queued.
	process.Close()
	if err := admin.Request(ctx); err != nil {
		t.Fatalf("request failed while the payment process is down: %v", err)
	}
	var queued int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM commerce.payment_reconciliation_runs WHERE status='running'").Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("queued=%d err=%v", queued, err)
	}
}

func TestWakeRouteAcceptsOnlyPost(t *testing.T) {
	var woke atomic.Int64
	mux := http.NewServeMux()
	mux.Handle("POST "+paymentledger.AdminWakePath, paymentledger.WakeHandler(func() { woke.Add(1) }))
	for method, want := range map[string]int{"GET": 405, "POST": 204} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, paymentledger.AdminWakePath, nil))
		if w.Code != want {
			t.Fatalf("%s: %d", method, w.Code)
		}
	}
	if woke.Load() != 1 {
		t.Fatalf("woke %d times", woke.Load())
	}
	var none *paymentledger.AdminClient
	if err := none.Wake(t.Context()); err == nil {
		t.Fatal("a missing client reported a wake")
	}
}
