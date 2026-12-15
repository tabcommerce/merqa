package notifications

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"tabcommerce.io/platform/eventbus"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/pgtest/roletest"
)

// CASE-REPLAY-ORDER-NOTIFICATIONS: an email event is superseded once this group has processed a later
// email event about the same resource of the same store; earlier events, other resources, other stores
// and later events it has not processed do not count.
func TestSupersededByALaterProcessedEmailOfTheSameResource(t *testing.T) {
	db := roletest.SchemaOnly(t, pgtest.IsolatedPool(t))
	ctx := context.Background()
	topic := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := eventbus.Initialize(ctx, db, topic); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), "DROP TABLE "+pgx.Identifier{"watermill_" + topic}.Sanitize()+", "+pgx.Identifier{"watermill_offsets_" + topic}.Sanitize())
	})
	store, other := pgtest.Store(t, db), uuid.New()
	publish := func(store uuid.UUID, order, template string, processed bool) string {
		t.Helper()
		id := uuid.NewString()
		body := `{"id":"` + id + `","store_id":"` + store.String() + `","type":"order.updated","resource":{"kind":"order","id":"` + order + `"},"changes":{"template":"` + template + `"}}`
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := eventbus.PublishTx(ctx, tx, topic, id, []byte(body), slog.New(slog.DiscardHandler)); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if processed {
			receipt(t, db, store, id)
		}
		return id
	}
	check := func(event string, want bool) {
		t.Helper()
		if got, err := Superseded(ctx, db, topic, event); err != nil || got != want {
			t.Fatalf("superseded = %v, %v; want %v", got, err, want)
		}
	}
	publish(store, "7", "order_processing", true) // earlier: does not count
	old := publish(store, "7", "order_processing", false)
	publish(store, "8", "order_completed", true) // another order
	publish(other, "7", "order_completed", true) // another store
	publish(store, "7", "", false)               // not an email: Consume leaves no receipt for it
	check(old, false)
	later := publish(store, "7", "order_completed", false)
	check(old, false) // not processed by this group (yet)
	receipt(t, db, store, later)
	check(old, true)
	check(uuid.NewString(), false) // not in the log
}

func receipt(t *testing.T, db *pgxpool.Pool, store uuid.UUID, event string) {
	t.Helper()
	if _, err := db.Exec(context.Background(), `INSERT INTO event_consumptions(event_id,consumer) VALUES ($1, 'notifications')`, event); err != nil {
		t.Fatal(err)
	}
}
