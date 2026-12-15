package notifications

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
)

// A burst queues every local event and ignores a foreign event on the same bus.
func TestStoreBurstQueuesLocalEventsOnly(t *testing.T) {
	db := pgtest.Pool(t)
	ctx := context.Background()
	bursting, quiet := pgtest.Store(t, db), uuid.New()
	queue, err := riverqueue.New(db, &river.Config{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{DB: db, Queue: queue})
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM river_job WHERE kind='notification_email' AND args->>'store_id' = ANY($1::text[])`, []string{bursting.String(), quiet.String()})
	})
	event := func(store uuid.UUID) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"id": uuid.New(), "store_id": store, "type": "email.requested", "changes": map[string]string{"template": "customer_processing_order"}})
		if err := s.Consume(ctx, raw); err != nil {
			t.Fatal(err)
		}
	}
	const burst = 30
	for range burst {
		event(bursting)
	}
	event(quiet)

	rows, err := db.Query(ctx, `SELECT args->>'store_id' FROM river_job WHERE kind='notification_email' AND queue='notifications' AND state='available'
		AND args->>'store_id' = ANY($1::text[]) ORDER BY priority, scheduled_at, id`, []string{bursting.String(), quiet.String()})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for rows.Next() {
		var store string
		if err := rows.Scan(&store); err != nil {
			t.Fatal(err)
		}
		order = append(order, store)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(order) != burst {
		t.Fatalf("%d jobs for %d events", len(order), burst)
	}
	for _, store := range order {
		if store != bursting.String() {
			t.Fatalf("queued foreign store %s", store)
		}
	}
}
