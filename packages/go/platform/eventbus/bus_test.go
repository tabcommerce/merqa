package eventbus

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	platformdb "tabcommerce.io/platform/db"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
	"tabcommerce.io/platform/wake"
)

func TestPostgresFanoutAndRedelivery(t *testing.T) {
	pool := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	topic := "test_" + uuid.NewString()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := Initialize(ctx, pool, topic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, name := range []string{"watermill_" + topic, "watermill_offsets_" + topic} {
			if _, err := pool.Exec(context.Background(), "DROP TABLE "+pgx.Identifier{name}.Sanitize()); err != nil {
				t.Error(err)
			}
		}
	})
	subA, err := Subscriber(pool, topic, "notifications", logger)
	if err != nil {
		t.Fatal(err)
	}
	defer subA.Close()
	subB, err := Subscriber(pool, topic, "inventory", logger)
	if err != nil {
		t.Fatal(err)
	}
	defer subB.Close()
	a, err := subA.Subscribe(ctx, topic)
	if err != nil {
		t.Fatal(err)
	}
	b, err := subB.Subscribe(ctx, topic)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	body := json.RawMessage(`{"type":"order.paid"}`)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = PublishTx(ctx, tx, topic, id, body, logger); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-a:
		if m.UUID != id {
			t.Fatalf("got %s", m.UUID)
		}
		m.Nack()
	case <-ctx.Done():
		t.Fatal("first consumer missed event")
	}
	select {
	case m := <-a:
		if m.UUID != id {
			t.Fatal("redelivery changed ID")
		}
		m.Ack()
	case <-ctx.Done():
		t.Fatal("unacknowledged event was lost")
	}
	select {
	case m := <-b:
		if m.UUID != id {
			t.Fatal("second group missed event")
		}
		m.Ack()
	case <-ctx.Done():
		t.Fatal("second consumer missed event")
	}
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = PublishTx(ctx, tx, topic, uuid.NewString(), body, logger); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM "watermill_`+topic+`"`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("rollback leaked message: count=%d error=%v", count, err)
	}
}

func TestCleanupWaitsForEveryConsumer(t *testing.T) {
	pool := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx := context.Background()
	topic := "cleanup_" + uuid.NewString()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := Initialize(ctx, pool, topic); err != nil {
		t.Fatal(err)
	}
	messages := pgx.Identifier{"watermill_" + topic}.Sanitize()
	offsets := pgx.Identifier{"watermill_offsets_" + topic}.Sanitize()
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DROP TABLE "+messages+", "+offsets) })
	tx, _ := pool.Begin(ctx)
	if err := PublishTx(ctx, tx, topic, uuid.NewString(), []byte(`{}`), logger); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(time.Hour)
	if n, err := Cleanup(ctx, pool, topic, []string{"notifications"}, cutoff); err != nil || n != 0 {
		t.Fatal("deleted before registration", n, err)
	}
	_, err := pool.Exec(ctx, "INSERT INTO "+offsets+" SELECT 'notifications',\"offset\",transaction_id FROM "+messages)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, "INSERT INTO "+offsets+" VALUES('other',0,'0')")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := Cleanup(ctx, pool, topic, []string{"notifications"}, cutoff); err != nil || n != 0 {
		t.Fatal("deleted unconsumed event", n, err)
	}
	_, err = pool.Exec(ctx, "UPDATE "+offsets+" SET (offset_acked,last_processed_transaction_id)=(SELECT \"offset\",transaction_id FROM "+messages+")")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := Cleanup(ctx, pool, topic, []string{"notifications"}, time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatal("ignored retention", n, err)
	}
	if n, err := Cleanup(ctx, pool, topic, []string{"notifications"}, cutoff); err != nil || n != 1 {
		t.Fatal("did not remove consumed event", n, err)
	}
}

// Messages answers the payload a subscriber received, byte for byte, the first copy of a republished
// ID, and nothing for an ID that is not in the log.
func TestMessagesReadsWhatSubscribersReceive(t *testing.T) {
	pool := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	topic := "messages_" + uuid.NewString()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := Initialize(ctx, pool, topic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP TABLE "+pgx.Identifier{"watermill_" + topic}.Sanitize()+", "+pgx.Identifier{"watermill_offsets_" + topic}.Sanitize())
	})
	id, again := uuid.NewString(), uuid.NewString()
	body := []byte(`{"id": "x",  "store_id":"s", "n": 1.50, "u": "é"}`)
	for _, m := range []struct {
		id   string
		body []byte
	}{{id, body}, {again, []byte(`{"first":true}`)}, {again, []byte(`{"first":false}`)}} {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = PublishTx(ctx, tx, topic, m.id, m.body, logger); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sub, err := Subscriber(pool, topic, "reader", logger)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ch, err := sub.Subscribe(ctx, topic)
	if err != nil {
		t.Fatal(err)
	}
	var received []byte
	select {
	case m := <-ch:
		received = m.Payload
		m.Ack()
	case <-ctx.Done():
		t.Fatal("no message")
	}
	got, err := Messages(ctx, pool, topic, []string{id, again, uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got[id]) != string(received) || string(got[id]) != string(body) || string(got[again]) != `{"first":true}` {
		t.Fatalf("messages %q, received %q", got, received)
	}
}

func TestPublisherWakesSubscriberAfterDelayedCommit(t *testing.T) {
	seed := pgtest.IsolatedPool(t)
	pgtest.Store(t, seed)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runtimeCtx := platformdb.WithCorePool(wake.WithScheduler(ctx, wake.New(0)))
	pool, err := platformdb.OpenPool(runtimeCtx, platformdb.PoolConfig{DSN: seed.Config().ConnConfig.ConnString()})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	topic := "delayed_" + uuid.NewString()
	if err := Initialize(ctx, pool, topic); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	sub, err := Subscriber(pool, topic, "delayed", logger)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	ch, err := sub.Subscribe(ctx, topic)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	id := uuid.NewString()
	if err := PublishTx(ctx, tx, topic, id, []byte(`{}`), logger); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
		t.Fatal("event was delivered before commit")
	case <-time.After(150 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-ch:
		if msg.UUID != id {
			t.Fatalf("received %q, want %q", msg.UUID, id)
		}
		msg.Ack()
	case <-ctx.Done():
		t.Fatal("committed event was not delivered on the local wake")
	}
}
