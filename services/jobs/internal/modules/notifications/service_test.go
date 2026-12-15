package notifications

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	domain "tabcommerce.io/domain/notifications"
	"tabcommerce.io/platform/pgtest"
	"tabcommerce.io/platform/riverqueue"
	"testing"
)

func TestRetiredTakeoverSettlesWithoutExternalDelivery(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	ctx := context.Background()
	s := New(Deps{DB: db})
	for _, state := range []string{"pending", "sending", "accepted", "failed", "unknown", "skipped"} {
		id := uuid.New()
		if _, err := db.Exec(ctx, `INSERT INTO notification_deliveries(event_id,template,state,provider) VALUES ($1, 'customer_code', $2, 'resend')`, id, state); err != nil {
			t.Fatal(err)
		}
		job := &river.Job[domain.JobArgs]{JobRow: &rivertype.JobRow{Attempt: 25, MaxAttempts: 25}, Args: domain.JobArgs{StoreID: store, EventID: id}}
		if err := s.Work(ctx, job); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := db.QueryRow(ctx, `SELECT state FROM notification_deliveries WHERE event_id=$1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		want := state
		if state == "pending" {
			want = "skipped"
		}
		if state == "sending" {
			want = "unknown"
		}
		if got != want {
			t.Errorf("exhausted %s = %s, want %s", state, got, want)
		}
	}
}
func TestDeletedStoreDoesNotBlockConsumer(t *testing.T) {
	db := pgtest.Pool(t)
	s := New(Deps{DB: db})
	ctx := context.Background()
	args := domain.JobArgs{StoreID: uuid.New(), EventID: uuid.New()}
	raw, _ := json.Marshal(map[string]any{"id": args.EventID, "store_id": args.StoreID, "changes": map[string]string{"template": "customer_code"}})
	if err := s.Consume(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if err := s.Work(ctx, &river.Job[domain.JobArgs]{Args: args}); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryKeepsOnlyOrderIdentity(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	queue, err := riverqueue.New(db, &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db, Queue: queue})
	for _, tc := range []struct {
		kind, id, parent string
		want             int64
	}{
		{"order", "91", "", 91}, {"withdrawal", "42", "91", 91}, {"withdrawal", "42", "", 0}, {"customer", "91", "", 0}, {"order", "bad", "", 0},
	} {
		event := uuid.New()
		raw, _ := json.Marshal(map[string]any{"id": event, "store_id": store, "type": "email.requested", "resource": map[string]string{"kind": tc.kind, "id": tc.id, "parent_id": tc.parent}, "changes": map[string]string{"template": "merchant_withdrawal"}})
		if err := svc.Consume(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
		var id int64
		var recipient, number string
		if err := db.QueryRow(t.Context(), `SELECT order_id,recipient,order_number FROM notification_deliveries WHERE event_id=$1`, event).Scan(&id, &recipient, &number); err != nil || id != tc.want || recipient != "" || number != "" {
			t.Fatalf("%+v: %d %q %q %v", tc, id, recipient, number, err)
		}
	}
}

func TestNativeOrderNotificationRequiresVerifiedProvider(t *testing.T) {
	db := pgtest.Pool(t)
	store := pgtest.Store(t, db)
	id := uuid.New()
	if _, err := db.Exec(t.Context(), `INSERT INTO commerce.orders(id,number,billing_address) VALUES (9, 'N9', '{"email":"buyer@example.test"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO notification_deliveries(event_id,order_id,template) VALUES ($1, 9, 'customer_processing_order')`, id); err != nil {
		t.Fatal(err)
	}
	if err := New(Deps{DB: db}).Work(t.Context(), &river.Job[domain.JobArgs]{Args: domain.JobArgs{StoreID: store, EventID: id}}); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := db.QueryRow(t.Context(), `SELECT failure_reason FROM notification_deliveries WHERE event_id=$1 AND state='failed'`, id).Scan(&reason); err != nil || reason != "no_provider" {
		t.Fatalf("reason %s error %v", reason, err)
	}
}
