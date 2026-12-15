package events

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"tabcommerce.io/platform/eventbus"

	"tabcommerce.io/domain/platformevents"
)

func TestVisitorCaptureIsBoundedAndDeduplicated(t *testing.T) {
	f := newIntakeFixture(t)
	old := platformevents.Consumers
	platformevents.Consumers = []platformevents.Consumer{platformevents.Apps}
	t.Cleanup(func() { platformevents.Consumers = old })
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	var first string
	s := New(Deps{DB: f.db, Logger: slog.Default(), Now: func() time.Time { return now }})
	for i := 0; i < visitorStoreLimit; i++ {
		receipt, err := s.Observe(context.Background(), f.store, "product.viewed", 19, 128)
		if err != nil || !receipt.Stored {
			t.Fatal(receipt, err)
		}
		if i == 0 {
			first = receipt.ID
		}
		if receipt.ID != first {
			t.Fatal("duplicate changed identity")
		}
		if i == 1 {
			if n, m := f.stored(t, receipt.ID); n != 1 || m != 1 {
				t.Fatal(n, m)
			}
		}
	}
	messages, err := eventbus.Messages(context.Background(), f.db, eventbus.Topic, []string{first})
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err := json.Unmarshal(messages[first], &stored); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"kind": "subscribed_product", "id": "19", "parent_id": "128"}
	if len(stored) != 7 || !reflect.DeepEqual(stored["resource"], want) {
		t.Fatal("unexpected data in persisted browsing envelope")
	}
	if _, err := s.Observe(context.Background(), f.store, "cart.added", 19, 128); !errors.Is(err, ErrRateLimited) {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, err := s.Observe(context.Background(), f.store, "cart.added", 19, 128); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Minute)
	again, err := s.Observe(context.Background(), f.store, "product.viewed", 19, 128)
	if err != nil || !again.Stored || again.ID == first {
		t.Fatal("new half-hour did not admit another view", again, err)
	}
	if _, err := s.Observe(context.Background(), f.store, "order.paid", 19, 128); !errors.Is(err, ErrEnvelope) {
		t.Fatal(err)
	}
}
