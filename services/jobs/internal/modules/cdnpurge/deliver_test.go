package cdnpurge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"tabcommerce.io/jobs/internal/persistence/postgres/sqlc"
	"tabcommerce.io/platform/hostsignal"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
)

func TestNoOutboxWithoutHost(t *testing.T) {
	db := pgtest.DB(t)
	pgtest.Store(t, db)
	if _, err := db.Exec(t.Context(), "UPDATE stores SET password_enabled=true"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM commerce.cdn_purge_outbox").Scan(&count); err != nil || count != 0 {
		t.Fatalf("outbox = %d (%v)", count, err)
	}
}

func TestPurgeDeliverySignedAndRetried(t *testing.T) {
	db := pgtest.DB(t)
	ctx := t.Context()
	const token = "test-shop-secret"
	status := http.StatusServiceUnavailable
	var bodies []string
	host := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		stamp := r.Header.Get("X-Merqa-Time")
		mac := hmac.New(sha256.New, []byte(token))
		fmt.Fprintf(mac, "%s.%s", stamp, raw)
		if stamp == "" || r.Header.Get("X-Merqa-Signature") != fmt.Sprintf("%x", mac.Sum(nil)) || r.Header.Get("Authorization") != "Bearer "+token || r.Method != "POST" {
			t.Error("wrong signature or credentials")
		}
		w.WriteHeader(status)
	}))
	defer host.Close()
	client, err := hostsignal.New(host.URL, token, host.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	s := Service{Queries: sqlc.New(db), Host: client, Open: func(context.Context) (bool, error) { return true, nil }}
	for _, tc := range []struct {
		id               string
		status, attempts int
		want             string
	}{{"retry", 503, 0, "pending"}, {"retry", 200, 1, "delivered"}, {"conflict", 409, 0, "dead"}, {"exhausted", 503, 7, "dead"}} {
		if tc.attempts != 1 {
			if _, err = db.Exec(ctx, "INSERT INTO commerce.cdn_purge_outbox(event_id,attempts) VALUES($1,$2)", tc.id, tc.attempts); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err = db.Exec(ctx, "UPDATE commerce.cdn_purge_outbox SET next_attempt_at=now() WHERE event_id=$1", tc.id); err != nil {
				t.Fatal(err)
			}
		}
		status = tc.status
		if ran, err := s.Deliver(ctx); !ran || err != nil {
			t.Fatalf("deliver %t %v", ran, err)
		}
		var state string
		var attempts int
		var due time.Time
		if err = db.QueryRow(ctx, "SELECT status,attempts,next_attempt_at FROM commerce.cdn_purge_outbox WHERE event_id=$1", tc.id).Scan(&state, &attempts, &due); err != nil || state != tc.want || attempts != tc.attempts+1 {
			t.Fatalf("%s: %s %d %v", tc.id, state, attempts, err)
		}
		if tc.want == "pending" && !due.After(time.Now()) {
			t.Fatal("no backoff")
		}
	}
	if bodies[0] != bodies[1] || bodies[0] != `{"event":"retry","revision":"1","scope":"shop"}` {
		t.Fatal(bodies)
	}
}

func TestCommittedPurgeWakesRiver(t *testing.T) {
	db := pgtest.DB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// This is the notification subscription provided by the active runtime.
	listener, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Release()
	if _, err = listener.Exec(ctx, "LISTEN merqa_cdn_purge"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "BEGIN; SET LOCAL merqa.cdn_purge='on'; INSERT INTO commerce.collections(mode) VALUES('manual'); COMMIT"); err != nil {
		t.Fatal(err)
	}
	notification, err := listener.Conn().WaitForNotification(ctx)
	if err != nil || notification.Channel != "merqa_cdn_purge" {
		t.Fatalf("commit wake: %v %v", notification, err)
	}
	if _, err = listener.Exec(ctx, "UNLISTEN merqa_cdn_purge"); err != nil {
		t.Fatal(err)
	}
	listener.Release()

	host := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }))
	defer host.Close()
	client, err := hostsignal.New(host.URL, "test-secret", host.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	w := &Worker{Service: &Service{Queries: sqlc.New(db), Host: client, Open: func(context.Context) (bool, error) { return true, nil }}}
	workers := river.NewWorkers()
	river.AddWorker(workers, w)
	queue, err := riverqueue.New(db, &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{"periodic": {MaxWorkers: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	completed, unsubscribe := queue.Subscribe(river.EventKindJobCompleted)
	defer unsubscribe()
	if err = queue.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer queue.Stop(ctx)
	select {
	case event := <-completed:
		if event.Job.Kind != (Args{}).Kind() {
			t.Fatalf("unexpected job: %s", event.Job.Kind)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var status string
	if err = db.QueryRow(ctx, "SELECT status FROM commerce.cdn_purge_outbox").Scan(&status); err != nil || status != "delivered" {
		t.Fatalf("delivery: %q %v", status, err)
	}
}
