package platformevents

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tabcommerce.io/domain/platformevents/internal/eventdb"
	"tabcommerce.io/platform/eventbus"
)

// Publish records identity-only events for an active subscription in the resource write transaction.
// Related variants share their product's parent ID. IDs may repeat when several locations moved stock.
func Publish(ctx context.Context, tx pgx.Tx, topic string, parent int64, ids ...int64) error {
	return publish(ctx, tx, topic, parent, 0, ids)
}

// QueueProviderOrder captures marketing admission at the native write. The
// independently validated payments receipt owns the webhook event and its ID.
func QueueProviderOrder(ctx context.Context, tx pgx.Tx, order int64) error {
	if ctx.Value(importContextKey{}) == true {
		return nil
	}
	return eventdb.New(tx).PublishNativeOrders(ctx, eventdb.PublishNativeOrdersParams{Topic: "order.created", Ids: []int64{order}, Publication: "klaviyo"})
}

func PublishRefund(ctx context.Context, tx pgx.Tx, order, refund int64) error {
	return publish(ctx, tx, "order.refunded", 0, refund, []int64{order})
}

func publish(ctx context.Context, tx pgx.Tx, topic string, parent, refund int64, ids []int64) error {
	if len(ids) == 0 || ctx.Value(importContextKey{}) == true {
		return nil
	}
	q := eventdb.New(tx)
	switch topic {
	case "order.created", "order.paid", "order.fulfilled":
		return q.PublishNativeOrders(ctx, eventdb.PublishNativeOrdersParams{Topic: topic, Ids: ids, Publication: "native"})
	}
	if topic != "order.refunded" {
		wanted, err := q.WebhookSubscribed(ctx, topic)
		if err != nil || !wanted {
			return err
		}
	}
	store, err := q.StoreIdentity(ctx)
	if err != nil {
		return err
	}
	parents := map[int64]int64{}
	kind, _, _ := strings.Cut(topic, ".")
	if kind == "inventory" {
		kind = "product"
		if parent == 0 {
			rows, err := q.StockOwnerParents(ctx, ids)
			if err != nil {
				return err
			}
			for _, r := range rows {
				parents[r.ID] = r.ProductID
			}
		}
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	at := time.Now().UTC()
	msgs := make([]eventbus.Entry, 0, len(ids))
	for _, id := range ids {
		resource := map[string]string{"kind": kind, "id": strconv.FormatInt(id, 10)}
		if p := max(parent, parents[id]); p != 0 {
			resource["parent_id"] = strconv.FormatInt(p, 10)
		}
		if refund != 0 {
			resource["refund_id"] = strconv.FormatInt(refund, 10)
		}
		event := uuid.New()
		raw, err := json.Marshal(map[string]any{"version": 1, "id": event, "store_id": store, "time": at, "type": topic, "origin": OriginPlatform, "resource": resource})
		if err != nil {
			return err
		}
		msgs = append(msgs, eventbus.Entry{ID: event.String(), Body: raw})
	}
	// Bound each multi-row INSERT below PostgreSQL's parameter limit for large variation families.
	for chunk := range slices.Chunk(msgs, 1000) {
		if err := eventbus.PublishMessagesTx(ctx, tx, eventbus.Topic, slog.Default(), chunk...); err != nil {
			return err
		}
	}
	return nil
}

// PublishShipment records an opted-in package independently of the whole order's status.
func PublishShipment(ctx context.Context, tx pgx.Tx, order int64, fulfillment uuid.UUID) error {
	if ctx.Value(importContextKey{}) == true {
		return nil
	}
	store, err := eventdb.New(tx).StoreIdentity(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"version": 1, "id": fulfillment, "store_id": store, "time": time.Now().UTC(), "origin": OriginPlatform, "type": "shipment.created", "resource": map[string]string{"kind": "order", "id": strconv.FormatInt(order, 10)}})
	if err != nil {
		return err
	}
	return eventbus.PublishTx(ctx, tx, eventbus.Topic, fulfillment.String(), body, slog.Default())
}
