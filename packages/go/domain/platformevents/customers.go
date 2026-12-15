package platformevents

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/platform/eventbus"
)

// CustomerHook records a delivery decision while the customer mutation is still locked.
type CustomerHook func(context.Context, pgx.Tx, uuid.UUID, []byte) error

// PublishCustomers writes identity-only notifications and runs the registered
// delivery hook in the caller's transaction. The marker prevents a bus replay
// from evaluating consent again after an earlier decision to suppress delivery.
func PublishCustomers(ctx context.Context, tx pgx.Tx, store uuid.UUID, topic string, hook CustomerHook, ids ...int64) error {
	if topic != "customer.created" && topic != "customer.updated" {
		return errors.New("invalid customer topic")
	}
	entries := make([]eventbus.Entry, 0, len(ids))
	for _, id := range ids {
		event := uuid.NewString()
		raw, err := json.Marshal(map[string]any{"id": event, "version": 1, "store_id": store, "time": time.Now().UTC(), "origin": OriginPlatform, "type": topic, "resource": map[string]string{"kind": "customer", "id": strconv.FormatInt(id, 10)}, "klaviyo_evaluated": hook != nil})
		if err != nil {
			return err
		}
		if hook != nil {
			if err := hook(ctx, tx, store, raw); err != nil {
				return err
			}
		}
		entries = append(entries, eventbus.Entry{ID: event, Body: raw})
	}
	if len(entries) == 0 {
		return nil
	}
	return eventbus.PublishMessagesTx(ctx, tx, eventbus.Topic, slog.Default(), entries...)
}
