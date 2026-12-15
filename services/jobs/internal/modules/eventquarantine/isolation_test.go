package eventquarantine

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
)

// Run in the Jobs gate with an observer on the failing group's connections.
func TestFailingGroupOthersProceed(t *testing.T) {
	if os.Getenv("PW_JOBS_SESSION_TEST") != "1" {
		t.Skip("run serially in the Jobs gate: requires an exclusive snapshot window")
	}
	db := pgtest.IsolatedPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), HandleTimeout+5*time.Second)
	defer cancel()
	const topic = "group_isolation"
	if err := eventbus.Initialize(ctx, db, topic); err != nil {
		t.Fatal(err)
	}
	publish := func(body string) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			return eventbus.PublishTx(ctx, tx, topic, uuid.NewString(), []byte(body), discard())
		}); err != nil {
			t.Fatal(err)
		}
	}
	// A distinct application name lets the observer follow this specific subscriber
	// across its xid change without counting unrelated work in the database.
	cfg := db.Config()
	app := "group-a-" + uuid.NewString()
	cfg.ConnConfig.RuntimeParams["application_name"] = app
	a, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	start := func(pool *pgxpool.Pool, name string, handle func(context.Context, []byte) error) {
		c := Consumer{DB: pool, Topic: topic, Group: name, Consume: handle}
		wg.Go(func() {
			if err := c.Run(ctx); err != nil {
				t.Errorf("group %s: %v", name, err)
			}
		})
	}
	failing := make(chan struct{})
	inspected := make(chan struct{})
	var failures atomic.Int32
	var recovered atomic.Bool
	type delivery struct {
		body string
		at   time.Time
	}
	applied := make(chan delivery, 3)
	start(a, "a", func(ctx context.Context, payload []byte) error {
		if recovered.Load() {
			select {
			case applied <- delivery{string(payload), time.Now()}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if string(payload) != `"first"` {
			t.Errorf("group A skipped the failed event: %s", payload)
		}
		if failures.Add(1) == 2 {
			close(failing)
			select {
			case <-inspected:
			case <-ctx.Done():
			}
		}
		return errors.New("temporary failure")
	})
	received := make(chan string, 2)
	start(db, "b", func(ctx context.Context, payload []byte) error {
		select {
		case received <- string(payload):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	publish(`"first"`)
	select {
	case <-failing:
	case <-ctx.Done():
		t.Fatal("group A did not retry")
	}
	var open bool
	if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE application_name=$1 AND xact_start IS NOT NULL)`, app).Scan(&open); err != nil || open {
		t.Fatalf("consumer held a transaction: %v, %v", open, err)
	}
	close(inspected)
	started := time.Now()
	publish(`"later"`)
	for _, want := range []string{`"first"`, `"later"`} {
		select {
		case got := <-received:
			if got != want {
				t.Fatalf("group B received %s, want %s", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("group B missed %s while group A kept retrying (%d attempts)", want, failures.Load())
		}
	}
	t.Logf("group B received the later event after %s while group A kept failing (%d attempts)", time.Since(started).Round(time.Millisecond), failures.Load())

	recovered.Store(true)
	var previous time.Time
	for _, want := range []string{`"first"`, `"later"`} {
		select {
		case got := <-applied:
			if got.body != want {
				t.Fatalf("recovery: got %s, want %s", got.body, want)
			}
			// An ack goes straight to the next queued message. The fixed 1s
			// Nack resend interval applies only to the message that failed.
			if !previous.IsZero() && got.at.Sub(previous) >= time.Second {
				t.Fatalf("retry delay followed success: %s", got.at.Sub(previous))
			}
			previous = got.at
		case <-ctx.Done():
			t.Fatalf("recovery missed %s", want)
		}
	}
}
